package main

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/appdir"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// pairingDataDir is the directory the pairing commands work in: --data-dir
// when given (tests, an unusual install), otherwise ~/.hufu-ssh, the same
// directory the vault and audit log live in.
func pairingDataDir(f *flags) (string, error) {
	if d := strings.TrimSpace(f.str("data-dir", "")); d != "" {
		return d, nil
	}
	return appdir.Dir()
}

// splitCSV splits a comma separated flag value, dropping empty items.
func splitCSV(v string) []string {
	var out []string
	for _, s := range strings.Split(v, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// pairErrCode reads the protocol code out of a *pairError, falling back to def
// for the plain errors (filesystem failures, unexpected I/O).
func pairErrCode(err error, def string) string {
	var pe *pairError
	if errors.As(err, &pe) && pe.Code != "" {
		return pe.Code
	}
	return def
}

// cmdServerPairDevice routes "server pair" and "server device ..." to this
// file. Everything else under "server" stays with daemoncmd.go (embedded, and
// whatever the running server adds later), so main.go only has to ask this
// question first.
func cmdServerPairDevice(args []string) (int, bool) {
	if len(args) == 0 {
		return 0, false
	}
	switch args[0] {
	case "pair":
		return cmdServerPair(args[1:]), true
	case "device":
		return cmdServerDevice(args[1:]), true
	}
	return 0, false
}

// cmdServerPair is "hufu-ssh server pair --device NAME --kind KIND --caps a,b
// --addr HOST:PORT [--data-dir DIR]". It runs on the server machine and prints
// one JSON object carrying the pairing URL, the server pin and the expiry.
func cmdServerPair(args []string) int {
	const op = "server pair"
	spec := map[string]bool{"device": true, "kind": true, "caps": true, "addr": true, "data-dir": true}
	f, err := parseFlags(args, spec)
	if err != nil {
		return failResp(op, proto.ErrUsage, err.Error())
	}
	if len(f.pos) > 0 {
		return failResp(op, proto.ErrUsage, "unexpected argument "+f.pos[0])
	}
	dir, err := pairingDataDir(f)
	if err != nil {
		return failResp(op, proto.ErrConfig, err.Error())
	}
	out, err := runServerPair(dir, f.str("device", ""), f.str("kind", ""), splitCSV(f.str("caps", "")), f.str("addr", ""), time.Now())
	if err != nil {
		return failResp(op, pairErrCode(err, proto.ErrConfig), err.Error())
	}
	return writeJSONLine(out)
}

// cmdServerDevice is "hufu-ssh server device list|revoke <id> [--data-dir DIR]".
func cmdServerDevice(args []string) int {
	const op = "server device"
	usage := "usage: hufu-ssh server device list | revoke <id> [--data-dir DIR]"
	if len(args) == 0 {
		return failResp(op, proto.ErrUsage, usage)
	}
	sub, rest := args[0], args[1:]
	f, err := parseFlags(rest, map[string]bool{"data-dir": true})
	if err != nil {
		return failResp(op, proto.ErrUsage, err.Error())
	}
	dir, err := pairingDataDir(f)
	if err != nil {
		return failResp(op, proto.ErrConfig, err.Error())
	}
	switch sub {
	case "list":
		if len(f.pos) > 0 {
			return failResp(op, proto.ErrUsage, "unexpected argument "+f.pos[0])
		}
		out, err := runServerDeviceList(dir)
		if err != nil {
			return failResp(op, pairErrCode(err, proto.ErrConfig), err.Error())
		}
		return writeJSONLine(out)
	case "revoke":
		if len(f.pos) != 1 {
			return failResp(op, proto.ErrUsage, usage)
		}
		out, err := runServerDeviceRevoke(dir, f.pos[0])
		if err != nil {
			return failResp(op, pairErrCode(err, proto.ErrConfig), err.Error())
		}
		return writeJSONLine(out)
	}
	return failResp(op, proto.ErrUsage, fmt.Sprintf("unknown device subcommand %q (want list or revoke)", sub))
}

// cmdConnect is "hufu-ssh connect <pair-url> [--name NAME] [--data-dir DIR]".
func cmdConnect(args []string) int {
	const op = "connect"
	f, err := parseFlags(args, map[string]bool{"name": true, "data-dir": true})
	if err != nil {
		return failResp(op, proto.ErrUsage, err.Error())
	}
	if len(f.pos) != 1 {
		return failResp(op, proto.ErrUsage, "usage: hufu-ssh connect <pair-url> [--name NAME] [--data-dir DIR]")
	}
	dir, err := pairingDataDir(f)
	if err != nil {
		return failResp(op, proto.ErrConfig, err.Error())
	}
	out, err := runConnect(dir, f.pos[0], f.str("name", ""), time.Now())
	if err != nil {
		return failResp(op, pairErrCode(err, proto.ErrConfig), err.Error())
	}
	return writeJSONLine(out)
}
