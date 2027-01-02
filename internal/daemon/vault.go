package daemon

import (
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/config"
	"github.com/nonex-code/hufu-ssh/internal/vault"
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
func (s *Server) lockVault() error {
	s.vaultSaveMu.Lock()
	defer s.vaultSaveMu.Unlock()
	s.vaultMu.Lock()
	s.vaultKey = ""
	s.vaultMu.Unlock()
	s.locked.Store(true)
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
func (s *Server) ownConfigWrite(fn func(*config.Config) error) error {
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
	return nil
}

// ownPinHostKey persists a key trusted on first use into the vault, the same
// decision the window's trust dialog records.
func (s *Server) ownPinHostKey(alias, fingerprint string) error {
	return s.ownConfigWrite(func(cfg *config.Config) error {
		h := cfg.Hosts[alias]
		if h == nil || (h.HostKey != "" && h.HostKey != config.HostKeyTOFU) {
			return nil
		}
		h.HostKey = fingerprint
		// Pinning a key rewrites the vault: it is a catalogue revision too.
		cfg.ConfigRev++
		return nil
	})
}

// bumpLastUse is called on every request so the idle timer does not fire while
// a client is active.
func (s *Server) bumpLastUse() { s.lastUse.Store(time.Now().UnixNano()) }
