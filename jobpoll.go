package main

// The client side of jobs (design #115). On a network endpoint the server runs
// a cluster matrix or a runbook as a job: the request answers with a job id and
// the CLI waits by asking job_get until the job reaches a terminal state. The
// JSON it prints and the exit code it returns are the ones the local path has
// always produced; the local (non-mux) path is untouched.
//
// A server that does not serve the op as a job (an older daemon) answers
// unsupported, and the caller keeps its own client-side path, so an older
// server is never broken by a newer CLI.

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/nonex-code/hufu-ssh/internal/daemon"
	"github.com/nonex-code/hufu-ssh/internal/ipc"
	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/runbook"
)

// jobPollEvery is how often the CLI asks job_get while it waits for a job.
const jobPollEvery = 150 * time.Millisecond

// How a job run ended, as the CLI sees it.
const (
	jobStatusDone        = "done"        // the report is valid
	jobStatusUnsupported = "unsupported" // the server does not serve jobs: run it from here
	jobStatusError       = "error"       // the response carries the failure to print
)

// jobUnsupported reports whether a response means the server does not serve
// the op at all.
func jobUnsupported(resp proto.Response) bool {
	if resp.Error == nil {
		return false
	}
	return resp.Error.Code == proto.ErrUnsupported || strings.Contains(resp.Error.Message, "unknown op")
}

// startJob sends a job-producing op and returns the id the server answered
// with. status is jobStatusUnsupported when the server does not serve the op,
// jobStatusError when it refused, jobStatusDone when a job is running.
func startJob(ctx context.Context, ep ipc.Endpoint, op string, args map[string]any, host, session string) (string, proto.Response, string) {
	body, err := json.Marshal(args)
	if err != nil {
		return "", proto.Response{}, jobStatusUnsupported
	}
	resp := callAgent(ctx, ep, proto.Request{
		Op: op, Host: host, Source: proto.SourceCLI, Tool: op, SessionID: session, Args: body,
	})
	switch {
	case resp.Error != nil && jobUnsupported(resp):
		return "", resp, jobStatusUnsupported
	case resp.Error != nil:
		return "", resp, jobStatusError
	case resp.Job == "":
		return "", resp, jobStatusUnsupported
	}
	return resp.Job, resp, jobStatusDone
}

// waitJob polls job_get until the job is finished.
func waitJob(ctx context.Context, ep ipc.Endpoint, id string) (proto.JobInfo, proto.Response, bool) {
	for {
		resp := callAgent(ctx, ep, proto.Request{Op: "job_get", Source: proto.SourceCLI, Job: id})
		if resp.Error != nil || len(resp.Jobs) == 0 {
			return proto.JobInfo{}, resp, false
		}
		info := resp.Jobs[0]
		if proto.JobTerminal(info.State) {
			return info, resp, true
		}
		select {
		case <-ctx.Done():
			return info, resp, false
		case <-time.After(jobPollEvery):
		}
	}
}

// clusterRunJob runs a cluster matrix as a server-side job and waits for it.
func clusterRunJob(ctx context.Context, ep ipc.Endpoint, clusterName, taskID string, args map[string]any) (daemon.BatchReport, proto.Response, string) {
	id, resp, status := startJob(ctx, ep, "cluster_run", args, clusterName, taskID)
	if status != jobStatusDone {
		return daemon.BatchReport{}, resp, status
	}
	info, resp, ok := waitJob(ctx, ep, id)
	if !ok {
		return daemon.BatchReport{}, resp, jobStatusError
	}
	var report daemon.BatchReport
	if len(info.Result) > 0 {
		if err := json.Unmarshal(info.Result, &report); err != nil {
			return daemon.BatchReport{}, resp, jobStatusError
		}
	}
	return report, resp, jobStatusDone
}

// runbookRunJob runs one runbook on one host as a server-side job and waits
// for it.
func runbookRunJob(ctx context.Context, ep ipc.Endpoint, host, runID string, args map[string]any) (runbook.Report, proto.Response, string) {
	id, resp, status := startJob(ctx, ep, "runbook_run", args, host, runID)
	if status != jobStatusDone {
		return runbook.Report{}, resp, status
	}
	info, resp, ok := waitJob(ctx, ep, id)
	if !ok {
		return runbook.Report{}, resp, jobStatusError
	}
	var rep runbook.Report
	if len(info.Result) > 0 {
		if err := json.Unmarshal(info.Result, &rep); err != nil {
			return runbook.Report{}, resp, jobStatusError
		}
	}
	return rep, resp, jobStatusDone
}
