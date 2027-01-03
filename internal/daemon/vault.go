package daemon

import (
	"bytes"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/vault"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

// The vault in the server form ("hufu-ssh serve"): the daemon holds the master
// key itself, so it can drop it on demand (vault_lock: the process stays up,
// the catalogue and every pooled connection go away) and take a passphrase
// again later (unlock). A daemon built by agent.Open instead has OwnVault
// false and knows nothing about the key: agent keeps it.

// vaultLocked reports whether the master key has been dropped. While it is
// locked every request except server_info, unlock and vault_lock is refused
// with proto.ErrLocked.
func (s *Server) vaultLocked() bool { return s.locked.Load() }

// lockVault drops the master key and the decrypted catalogue, closes pooled
// connections, and leaves the process listening: the listener, TLS and device
// authentication all keep working, so a locked server can still be asked about
// itself and unlocked again.
//
// Every approval still waiting is closed here with proto.ErrLocked: while the
// vault is locked, decide and approval_list sit behind the lock gate
// (net.go lockedRefuses), so nobody could answer one and the request behind it
// would hang until its approval timeout (W8-A2).
func (s *Server) lockVault() error {
	s.vaultSaveMu.Lock()
	defer s.vaultSaveMu.Unlock()
	s.vaultMu.Lock()
	s.vaultKey = ""
	s.vaultMu.Unlock()
	s.locked.Store(true)
	if s.hub != nil {
		if n := s.hub.abortPending(proto.ErrLocked, "vault locked"); n > 0 {
			s.serverLogEvent(logInfo, "daemon", "", "vault locked: pending approvals refused", "count", n)
		}
	}
	empty, err := config.Parse([]byte(`{"hosts":{}}`), filepath.Dir(s.vaultPath))
	if err != nil {
		return fmt.Errorf("build an empty catalogue: %w", err)
	}
	s.SetConfig(empty)
	if s.pool != nil {
		s.pool.closeAll()
	}
	s.serverLogEvent(logInfo, "daemon", "", "vault locked; keys dropped, listener stays up")
	return nil
}

// unlockVault opens the vault with passphrase, swaps the catalogue in and
// keeps the key for later saves.
func (s *Server) unlockVault(passphrase string) error {
	if s.vaultPath == "" {
		return errors.New("this daemon holds no vault")
	}
	plain, err := vault.Load(s.vaultPath, passphrase)
	if err != nil {
		return err
	}
	cfg, err := config.Parse(plain, filepath.Dir(s.vaultPath))
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	s.vaultSaveMu.Lock()
	s.vaultMu.Lock()
	s.vaultKey = passphrase
	s.vaultMu.Unlock()
	s.vaultSaveMu.Unlock()
	s.SetConfig(cfg)
	s.locked.Store(false)
	s.serverLogEvent(logInfo, "daemon", "", "vault unlocked", "hosts", len(cfg.Aliases()))
	return nil
}

// ownConfigWrite is the catalogue writer for a daemon that holds the vault key
// itself (OwnVault): the same read-modify-write agent.saveLocked does in the
// window process — round trip through the parser, re-seal, then swap the live
// catalogue in.
//
// It is the one place the serve form's catalogue revision moves: one write of
// changed content is one revision, and the config subscription topic is told
// once, after the write landed (note carries the config_edit fields: summary,
// action). A write whose content did not change (a pin that decided nothing)
// rewrites nothing, moves nothing and announces nothing.
func (s *Server) ownConfigWrite(fn func(*config.Config) error, note map[string]any) error {
	s.vaultSaveMu.Lock()
	defer s.vaultSaveMu.Unlock()
	s.vaultMu.Lock()
	key, path := s.vaultKey, s.vaultPath
	s.vaultMu.Unlock()
	if key == "" || path == "" {
		return errors.New("the vault is locked")
	}
	cur := s.config()
	data, err := cur.Marshal()
	if err != nil {
		return err
	}
	fresh, err := config.Parse(data, filepath.Dir(path))
	if err != nil {
		return err
	}
	if err := fn(fresh); err != nil {
		return err
	}
	next, err := fresh.Marshal()
	if err != nil {
		return err
	}
	if bytes.Equal(next, data) {
		// Nothing changed: no write, no revision, no event.
		return nil
	}
	// The revision belongs to the write that landed, not to the editor: every
	// caller of this path (config_edit, first-use pins) gets it exactly once.
	fresh.ConfigRev++
	out, err := fresh.Marshal()
	if err != nil {
		return err
	}
	clean, err := config.Parse(out, filepath.Dir(path))
	if err != nil {
		return err
	}
	out, err = clean.Marshal()
	if err != nil {
		return err
	}
	if err := vault.Save(path, out, key); err != nil {
		return err
	}
	s.SetConfig(clean)
	s.publishConfigChanged(clean.ConfigRev, note)
	return nil
}

// writeConfig runs one catalogue edit through whichever writer this daemon
// has. The serve form's own writer bumps the revision and publishes
// config_changed itself; a writer handed in from outside (the embedded agent's
// UpdateConfig, which has no bus of its own) is announced here when the rev
// moved, so the config topic is told exactly once per write either way.
func (s *Server) writeConfig(fn func(*config.Config) error, note map[string]any) error {
	if s.ownConfigWriter {
		return s.ownConfigWrite(fn, note)
	}
	before := s.config().ConfigRev
	if err := s.onConfigWrite(fn, note); err != nil {
		return err
	}
	if rev := s.config().ConfigRev; rev != before {
		s.publishConfigChanged(rev, note)
	}
	return nil
}

// publishConfigChanged tells every subscriber of the config topic that the
// catalogue moved. note carries the config_edit fields (summary, action); a
// pin has none. A daemon without a bus (a bare Server in a test) says nothing.
func (s *Server) publishConfigChanged(rev int64, note map[string]any) {
	if s.bus == nil {
		return
	}
	ev := map[string]any{"type": "config_changed", "rev": rev}
	for k, v := range note {
		if k == "type" || k == "rev" {
			continue
		}
		ev[k] = v
	}
	s.bus.publish(wire.TopicConfig, ev)
}

// ownPinHostKey persists a key trusted on first use into the vault, the same
// decision the window's trust dialog records. ownConfigWrite moves the
// revision and announces the change: a pin rewrites the vault like any other
// edit.
func (s *Server) ownPinHostKey(alias, fingerprint string) error {
	return s.ownConfigWrite(func(cfg *config.Config) error {
		h := cfg.Hosts[alias]
		if h == nil || (h.HostKey != "" && h.HostKey != config.HostKeyTOFU) {
			return nil
		}
		h.HostKey = fingerprint
		return nil
	}, map[string]any{"summary": "pinned host key for " + alias})
}

// bumpLastUse is called on every request so the idle timer does not fire while
// a client is active.
func (s *Server) bumpLastUse() { s.lastUse.Store(time.Now().UnixNano()) }
