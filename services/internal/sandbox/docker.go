package sandbox

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	labelSandbox   = "unpilot.sandbox"
	labelWorkspace = "unpilot.workspace"
	labelToken     = "unpilot.agent-token"
	labelOwner     = "unpilot.owner"
	labelNode      = "unpilot.node"
	readyTimeout   = 20 * time.Second
)

func dockerBin() string {
	if b := os.Getenv("DOCKER_BIN"); b != "" {
		return b
	}
	return "docker"
}

// Docker runs sandboxes as containers. OCIRuntime "runsc" gives the gVisor
// boundary the design requires; "runc" (plain Docker) is accepted for local
// development only and is NOT a safe boundary for untrusted code (ADR-002).
type Docker struct {
	OCIRuntime string // runsc | runc | "" (daemon default)
	// Node scopes List to sandboxes this orchestrator booted, so two
	// orchestrators sharing a Docker host never reap each other's sandboxes.
	Node string
}

func (d *Docker) Name() string {
	if d.OCIRuntime == "" {
		return "docker"
	}
	return "docker+" + d.OCIRuntime
}

var safeID = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,64}$`)

func containerName(id string) string { return "unpilot-sb-" + id }
func volumeName(ws string) string    { return "unpilot-ws-" + ws }

func (d *Docker) docker(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, dockerBin(), args...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("docker %s: %v: %s", args[0], err, strings.TrimSpace(errb.String()))
	}
	return strings.TrimSpace(out.String()), nil
}

func (d *Docker) Boot(ctx context.Context, s SandboxSpec) (SandboxHandle, error) {
	if !safeID.MatchString(s.ID) || !safeID.MatchString(s.WorkspaceID) {
		return SandboxHandle{}, errors.New("sandbox: invalid id")
	}
	if s.Template != "" && !safeID.MatchString(s.Template) {
		return SandboxHandle{}, errors.New("sandbox: invalid template")
	}
	if s.Owner != "" && !safeID.MatchString(s.Owner) {
		return SandboxHandle{}, errors.New("sandbox: invalid owner")
	}
	network := s.Network
	if network == "" {
		network = "none"
	}
	name := containerName(s.ID)
	args := []string{
		"run", "-d", "--name", name, "--hostname", "unpilot",
		"--label", labelSandbox + "=" + s.ID,
		"--label", labelWorkspace + "=" + s.WorkspaceID,
		"--label", labelToken + "=" + s.AgentToken,
		"--label", labelNode + "=" + d.Node,
		"--label", labelOwner + "=" + s.Owner,
		"--network", network,
		"--cpus", strconv.FormatFloat(s.CPUs, 'f', -1, 64),
		"--memory", fmt.Sprintf("%dm", s.MemMB),
		"--memory-swap", fmt.Sprintf("%dm", s.MemMB),
		"--pids-limit", strconv.Itoa(s.PIDs),
		"--cap-drop", "NET_RAW",
		"--mount", "type=volume,src=" + volumeName(s.WorkspaceID) + ",dst=/workspace",
		"--mount", "type=volume,src=unpilot-cache-" + s.WorkspaceID + ",dst=/var/cache/unpilot",
		"-e", "UNPILOT_AGENT_TOKEN=" + s.AgentToken,
		"-e", "UNPILOT_SANDBOX_ID=" + s.ID,
	}
	if s.Template != "" {
		args = append(args, "-e", "UNPILOT_TEMPLATE="+s.Template)
	}
	if network != "none" && s.ProxyURL != "" {
		// The egress network is internal (no route out), so this proxy is
		// the only way out; it enforces the allowlist and AI blocklist.
		for _, k := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"} {
			args = append(args, "-e", k+"="+s.ProxyURL)
		}
		args = append(args, "-e", "NO_PROXY=localhost,127.0.0.1,::1", "-e", "no_proxy=localhost,127.0.0.1,::1")
	}
	if d.OCIRuntime != "" {
		args = append(args, "--runtime", d.OCIRuntime)
	}
	args = append(args, s.Image)
	if _, err := d.docker(ctx, args...); err != nil {
		return SandboxHandle{}, err
	}
	h := SandboxHandle{ID: s.ID, WorkspaceID: s.WorkspaceID, Addr: "docker-exec://" + name, AgentToken: s.AgentToken, Runtime: d.Name()}
	if err := d.waitReady(ctx, name); err != nil {
		logs, _ := d.docker(context.Background(), "logs", "--tail", "20", name)
		_ = d.Stop(context.Background(), h)
		return SandboxHandle{}, fmt.Errorf("%w\n%s", err, logs)
	}
	return h, nil
}

// waitReady polls until the agent socket exists.
func (d *Docker) waitReady(ctx context.Context, name string) error {
	ctx, cancel := context.WithTimeout(ctx, readyTimeout)
	defer cancel()
	for {
		if _, err := d.docker(ctx, "exec", name, "test", "-S", "/run/unpilot/agent.sock"); err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("sandbox: agent did not become ready within %s", readyTimeout)
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// Attach is a no-op: Docker mode binds the workspace volume at boot (§4.3:
// "dev skips the warm pool for binding").
func (d *Docker) Attach(context.Context, SandboxHandle, WorkspaceVolume) error { return nil }

// Snapshot: the workspace lives in a named Docker volume that outlives the
// container, so stopping is already durable on a single host.
// TODO(phase-8): chunked snapshots to object storage.
func (d *Docker) Snapshot(context.Context, SandboxHandle) (SnapshotRef, error) {
	return SnapshotRef{}, ErrNotSupported
}

func (d *Docker) Stop(ctx context.Context, h SandboxHandle) error {
	_, err := d.docker(ctx, "rm", "-f", containerName(h.ID))
	if err != nil && strings.Contains(err.Error(), "No such container") {
		return nil
	}
	return err
}

func (d *Docker) Dial(ctx context.Context, h SandboxHandle) (net.Conn, error) {
	return Dial(ctx, h.Addr)
}

func (d *Docker) Alive(ctx context.Context, h SandboxHandle) bool {
	out, err := d.docker(ctx, "inspect", "-f", "{{.State.Running}}", containerName(h.ID))
	return err == nil && out == "true"
}

func (d *Docker) List(ctx context.Context) ([]SandboxHandle, error) {
	out, err := d.docker(ctx, "ps", "--filter", "label="+labelSandbox, "--filter", "label="+labelNode+"="+d.Node,
		"--format", `{{.Label "`+labelSandbox+`"}}|{{.Label "`+labelWorkspace+`"}}|{{.Label "`+labelToken+`"}}|{{.Label "`+labelOwner+`"}}`)
	if err != nil {
		return nil, err
	}
	var hs []SandboxHandle
	for _, line := range strings.Split(out, "\n") {
		parts := strings.Split(strings.TrimSpace(line), "|")
		if len(parts) < 3 || parts[0] == "" {
			continue
		}
		owner := ""
		if len(parts) > 3 {
			owner = parts[3]
		}
		hs = append(hs, SandboxHandle{
			ID: parts[0], WorkspaceID: parts[1], AgentToken: parts[2], Owner: owner,
			Addr: "docker-exec://" + containerName(parts[0]), Runtime: d.Name(),
		})
	}
	return hs, nil
}

// DeleteWorkspaceData removes a workspace's volumes (workspace deletion).
func (d *Docker) DeleteWorkspaceData(ctx context.Context, workspaceID string) error {
	if !safeID.MatchString(workspaceID) {
		return errors.New("sandbox: invalid id")
	}
	_, err := d.docker(ctx, "volume", "rm", "-f", volumeName(workspaceID), "unpilot-cache-"+workspaceID)
	return err
}
