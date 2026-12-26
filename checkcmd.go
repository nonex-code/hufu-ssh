package main

import (
	"context"

	"github.com/nonex-code/hufu-ssh/internal/checks"
	"github.com/nonex-code/hufu-ssh/internal/facts"
	"github.com/nonex-code/hufu-ssh/internal/proto"
)

// cmdCheck is `hufu-ssh check [<host>] (--pack NAME | --profile NAME)
// [--facts FILE] [--endpoint ADDR]`.
//
// Without --facts the command collects facts over an ordinary OpExec (the same
// path `hufu-ssh facts` uses) and caches them; with --facts it never dials, so
// a review can be repeated offline. The verdict is in the payload, not in the
// exit code: a run that produced findings exits 0, and only a failed
// collection or a policy block keeps its own code.
func cmdCheck(args []string) int {
	spec := map[string]bool{"endpoint": true, "pack": true, "profile": true, "facts": true}
	f, err := parseFlags(args, spec)
	if err != nil {
		return failResp(proto.OpExec, proto.ErrUsage, err.Error())
	}
	if len(f.pos) > 1 {
		return failResp(proto.OpExec, proto.ErrUsage, "usage: hufu-ssh check <host> --pack NAME [--facts FILE]")
	}
	packName, profileName := f.str("pack", ""), f.str("profile", "")
	switch {
	case packName == "" && profileName == "":
		return failResp(proto.OpExec, proto.ErrUsage,
			"one of --pack or --profile is required (usage: hufu-ssh check <host> --pack NAME [--facts FILE])")
	case packName != "" && profileName != "":
		return failResp(proto.OpExec, proto.ErrUsage, "--pack and --profile are mutually exclusive")
	}
	host := ""
	if len(f.pos) == 1 {
		host = f.pos[0]
	}

	var snap facts.Facts
	if path := f.str("facts", ""); path != "" {
		// Offline: no dial, the snapshot file is the whole input.
		loaded, err := facts.LoadFile(path)
		if err != nil {
			return failResp(proto.OpExec, proto.ErrConfig, err.Error())
		}
		snap = loaded
		if host == "" {
			host = snap.Host
		}
	} else {
		if host == "" {
			return failResp(proto.OpExec, proto.ErrUsage,
				"usage: hufu-ssh check <host> --pack NAME [--facts FILE]")
		}
		ep, err := endpointFor(f)
		if err != nil {
			return failResp(proto.OpExec, proto.ErrConfig, err.Error())
		}
		collected, resp, ok := collectFacts(context.Background(), ep, host, "check")
		if !ok {
			return emit(resp)
		}
		snap = collected
		if _, err := facts.Save(host, snap); err != nil {
			// The verdict does not depend on the cache write.
			_ = err
		}
	}

	var findings []checks.Finding
	var ran []string
	if packName != "" {
		p, err := checks.LoadPack(packName)
		if err != nil {
			return failResp(proto.OpExec, proto.ErrConfig, err.Error())
		}
		findings = checks.RunPack(p, snap)
		ran = append(ran, p.ID)
	} else {
		p, err := checks.LoadProfile(profileName)
		if err != nil {
			return failResp(proto.OpExec, proto.ErrConfig, err.Error())
		}
		findings, err = checks.RunProfile(p, snap)
		if err != nil {
			return failResp(proto.OpExec, proto.ErrConfig, err.Error())
		}
		ran = append(ran, p.Packs...)
	}

	counts := checks.Count(findings)
	verdict := "pass"
	if counts.Fail > 0 {
		verdict = "fail"
	}
	out := map[string]any{
		"ok":                 true,
		"host":               host,
		"packs":              ran,
		"verdict":            verdict,
		"counts":             counts,
		"findings":           findings,
		"facts_collected_at": snap.CollectedAt,
		"offline":            f.str("facts", "") != "",
	}
	if packName != "" {
		out["pack"] = packName
	} else {
		out["profile"] = profileName
	}
	return writeJSONLine(out)
}
