package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	p "github.com/bivlabs/biv/core/protocol"
	"github.com/bivlabs/biv/internal/screen/conn"
)

type reviewTerminal struct {
	io.Reader
	io.Writer
}

type confirmRead func([]byte) (int, error)

func (r confirmRead) Read(b []byte) (int, error) { return r(b) }

func TestApprovalCLIReadsManagementFileOnlyAfterYes(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	dir := t.TempDir()
	socket := filepath.Join(dir, "rpc")
	save := func(file, secret string) error {
		raw, err := json.Marshal(map[string]any{"version": 1, "token": secret, "socket": socket})
		if err != nil {
			return err
		}
		return os.WriteFile(file, raw, 0600)
	}
	const secret = "fixture-management-value"
	hash := strings.Repeat("a", 64)
	id := "effect-reviewed"
	taskFile, managerFile := filepath.Join(dir, "task"), filepath.Join(dir, "manager")
	if err := save(taskFile, "fixture-task"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 2)
	cfg := conn.Config{Socket: socket, Pairing: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		client, server := net.Pipe()
		end, _ := ctx.Deadline()
		server.SetDeadline(end)
		go func() {
			defer server.Close()
			r := bufio.NewReader(server)
			for {
				line, err := r.ReadBytes('\n')
				if err != nil {
					if errors.Is(err, io.EOF) {
						err = nil
					}
					done <- err
					return
				}
				m, f := p.Decode(line)
				if f != nil || bytes.Contains(line, []byte(secret)) {
					done <- errors.New("invalid or secret-bearing wire message")
					return
				}
				var result any
				switch m.Method {
				case "session/initialize":
					var h p.InitializeParams
					if err := json.Unmarshal(m.Params, &h); err != nil {
						done <- err
						return
					}
					if h.Credential != "fixture-task" && h.Credential != p.PairingResponse("once", dir, secret) {
						done <- errors.New("wrong proof")
						return
					}
					result = p.InitializeResult{Protocol: p.Version, Incarnation: "test", Features: h.Features}
				case "session/attach":
					result = p.AttachResult{Mode: p.AttachSnapshot, Incarnation: "test", Snapshot: &p.Snapshot{}}
				case "approval/pair":
					result = p.ApprovalPairResult{Challenge: "once", Workspace: dir, Revision: 17, SHA256: hash, Class: "fixture", Targets: []p.ApprovalTarget{{Kind: "path", Value: "controlled-target"}}}
				case "approval/decideProtected":
					result = p.ApprovalResult{Approval: p.Approval{ID: id, Decision: new(p.DecisionApprove)}}
				default:
					done <- errors.New("unexpected method")
					return
				}
				b, err := json.Marshal(result)
				if err == nil {
					b, err = p.Encode(p.Message{ID: m.ID, Result: b})
				}
				if err == nil {
					_, err = server.Write(b)
				}
				if err != nil {
					done <- err
					return
				}
			}
		}()
		return client, nil
	}}
	args := []string{"decide", "--approval", id, "--sequence", "17", "--sha256", hash, "--decision", "approve", "run"}
	for _, tc := range []struct {
		name, answer string
		wantLoads    int
	}{{"pipe", "yes\n", 0}, {"decline", "no\n", 0}, {"confirm", "yes\n", 1}} {
		t.Run(tc.name, func(t *testing.T) {
			var out, tty bytes.Buffer
			var answered bool
			loads := 0
			endpoint := approvalFiles(cfg, taskFile, managerFile)
			read := endpoint.loadManagement
			endpoint.loadManagement = func() (string, error) {
				loads++
				if !answered || !strings.Contains(tty.String(), `"controlled-target"`) {
					return "", errors.New("credential load preceded review or consent")
				}
				return read()
			}
			cmd := command{io: Streams{In: strings.NewReader(tc.answer), Out: &out, Err: &out}, approvalEndpoint: func() (approvalEndpoint, error) { return endpoint, nil }}
			if tc.name != "pipe" {
				cmd.reviewTerminal = func(io.Reader) (io.ReadWriteCloser, error) {
					return reviewTerminal{confirmRead(func(b []byte) (int, error) {
						if !strings.Contains(tty.String(), `"controlled-target"`) {
							return 0, errors.New("target not shown")
						}
						if tc.wantLoads == 1 {
							if err := save(managerFile, secret); err != nil {
								return 0, err
							}
						}
						answered = true
						return copy(b, tc.answer), nil
					}), &tty}, nil
				}
			}
			err := cmd.approvals(ctx, args)
			if loads != tc.wantLoads || (err == nil) != (tc.wantLoads == 1) {
				t.Fatalf("loads=%d want=%d err=%v", loads, tc.wantLoads, err)
			}
			if tc.name == "pipe" && !errors.Is(err, errNoTerminal) || tc.name == "decline" && !answered {
				t.Fatal("terminal branch not exercised")
			}
			for range 1 + tc.wantLoads {
				select {
				case err := <-done:
					if err != nil {
						t.Fatal(err)
					}
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
			if tc.wantLoads == 1 {
				var result p.ApprovalResult
				if err := json.Unmarshal(out.Bytes(), &result); err != nil || result.Approval.ID != id {
					t.Fatal("invalid receipt")
				}
			}
			if strings.Contains(out.String()+tty.String()+strings.Join(args, " "), secret) {
				t.Fatal("invalid or secret-bearing receipt")
			}
		})
	}
}

func (reviewTerminal) Close() error { return nil }

func TestApprovalCredentialWaitsForTerminalReview(t *testing.T) {
	review := p.ApprovalPairResult{Workspace: "/work", Targets: []p.ApprovalTarget{{Kind: "path", Value: "one\nfile"}}}
	for _, tc := range []struct {
		name, input     string
		pipe, confirmed bool
	}{{"pipe", "yes\n", true, false}, {"decline", "no\n", false, false}, {"incomplete", "yes", false, false}, {"confirm", "yes\n", false, true}} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			in := strings.NewReader(tc.input)
			loaded := false
			terminal := func(r io.Reader) (io.ReadWriteCloser, error) {
				if tc.pipe {
					return approvalTerminal(r)
				}
				return reviewTerminal{r, &out}, nil
			}
			err := confirmApproval(in, review, "approve", terminal, func() error {
				loaded = true
				if in.Len() != 0 || !strings.Contains(out.String(), `"one\nfile"`) {
					return errors.New("credential requested before target review")
				}
				return nil
			})
			if loaded != tc.confirmed || (err == nil) != tc.confirmed || tc.pipe && out.Len() != 0 {
				t.Fatalf("load=%t err=%v", loaded, err)
			}
		})
	}
}
