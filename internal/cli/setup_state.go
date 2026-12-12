package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/bivlabs/biv/internal/activation"
	"github.com/bivlabs/biv/internal/client"
	"github.com/bivlabs/biv/skills"
)

type setupComponent struct {
	State  string `json:"state"`
	Repair string `json:"repair,omitempty"`
	Reason string `json:"reason,omitempty"`
}

type setupReceipt struct {
	Components map[string]setupComponent `json:"components"`
	Next       string                    `json:"next"`
	Details    map[string]string         `json:"details,omitempty"`
}

type setupRow struct{ id, en, ko string }

var setupRows = []setupRow{
	{"biv", "Biv can't open yet.", "아직 Biv를 열 수 없어요."},
	{"biv-core", "Biv can't start your work yet.", "아직 Biv가 작업을 시작할 수 없어요."},
	{"computer", "Biv can't use this Mac yet. Part of Biv wasn't installed.", "아직 Biv가 이 컴퓨터를 사용할 수 없어요. 설치되지 않은 부분이 있어요."},
	{"browser", "Biv can't open web pages yet.", "아직 Biv가 웹페이지를 열 수 없어요."},
	{"bun", "Some add-ons can't run yet.", "아직 일부 추가 기능을 사용할 수 없어요."},
	{"uv", "Some add-ons can't run yet.", "아직 일부 추가 기능을 사용할 수 없어요."},
	{"python", "Biv can't run calculations yet.", "아직 Biv가 계산을 실행할 수 없어요."},
	{"undo", setupUndoOff.en, setupUndoOff.ko},
	{"code-checks", "", ""},
	{"sign-in", "Sign in so Biv can work with your subscription.", "Biv가 구독을 사용할 수 있도록 로그인해요."},
	{"shell-hints", "", ""},
}

func newSetupReceipt() setupReceipt {
	r := setupReceipt{Components: make(map[string]setupComponent), Details: make(map[string]string)}
	for _, row := range setupRows {
		r.Components[row.id] = setupComponent{State: "unchecked"}
	}
	return r
}

func (r *setupReceipt) set(id, state, repair string) {
	if state == "ready" {
		repair = ""
	} else if r.Next == "" && state != "unsupported" {
		r.Next = repair
	}
	r.Components[id] = setupComponent{State: state, Repair: repair}
}

func setupAgain(core, dir string) string {
	s := "biv setup"
	if core != "" {
		s += " --biv-core " + quoteSetup(core)
	}
	if dir != "" {
		s += " --data-dir " + quoteSetup(dir)
	}
	return s
}

func (c command) finishSetup(ctx context.Context, talk *setupTalk, r setupReceipt, ask bool, cause error) error {
	choose := func(en, ko string) string {
		if talk.lang == "ko" {
			return ko
		}
		return en
	}
	message := map[string]string{}
	for _, row := range setupRows {
		message[row.id] = choose(row.en, row.ko)
	}
	switch r.Components["undo"].Reason {
	case "apple_tools_installing":
		message["undo"] = setupSay(talk.lang, setupUndoInstalling)
	case "git_missing":
		message["undo"] = choose("Undo is off. Install Git, then run biv setup --repair.", "아직 파일을 되돌릴 수 없어요. Git을 설치한 뒤 biv setup --repair를 실행해요.")
	}
	if r.Components["sign-in"].State == "unchecked" {
		message["sign-in"] = choose("Biv couldn't check your sign-in.", "Biv가 로그인 상태를 확인할 수 없어요.")
	}
	if words, ok := computerWords[r.Components["computer"].State]; ok {
		message["computer"] = choose(words[0], words[1])
	}
	if r.Next == "" {
		r.Next = r.Components["undo"].Repair
	}
	if r.Next == "" && cause != nil {
		r.Next = "biv setup --repair"
	}
	ready := r.Next == ""
	if ready {
		r.Next = "biv"
	}
	if talk.quiet {
		if err := c.print(r); err != nil {
			return err
		}
	} else {
		if err := talkGap(talk); err != nil {
			return err
		}
		seen := map[string]bool{}
		for _, row := range setupRows {
			if r.Components[row.id].Repair != "" && !seen[message[row.id]] {
				if _, err := fmt.Fprintln(c.io.Out, message[row.id]); err != nil {
					return err
				}
				seen[message[row.id]] = true
			}
		}
		if ready && ask {
			if _, err := fmt.Fprintln(c.io.Out, choose("Type what you'd like Biv to do, then press Enter.", "Biv에 맡기고 싶은 일을 적고 Enter를 눌러요.")); err != nil {
				return err
			}
			return Run(ctx, nil, c.io)
		}
		next := r.Next
		if next == "rerun_original_installer" {
			next = choose("Run your original Biv installer again.", "처음 사용한 Biv 설치 파일을 다시 실행해요.")
		}
		if _, err := fmt.Fprintln(c.io.Out, next); err != nil {
			return err
		}
	}
	if cause != nil {
		return &openError{cause: cause, text: choose("Setup isn't complete yet.", "아직 준비가 끝나지 않았어요.")}
	}
	return nil
}

var errSetupDependencies = errors.New("incomplete dependency setup")

func upkeepOptions(paths localPaths) activation.UpkeepOptions {
	opts := activation.UpkeepOptions{Now: time.Now(),
		SkillPack: func() (string, error) {
			folder, err := packFolder()
			if err != nil {
				return "", err
			}
			return skills.Unpack(folder)
		},
		RemovePack: func(ctx context.Context, path string) error {
			connection := activation.New(paths.registration, paths.socket)
			if err := connection.MarkPrepared(ctx); err != nil {
				return err
			}
			_, err := client.NewManagementWithCapability(connection.DialContext, connection.ManagementCapability).ChangeSkillPack(ctx, "remove", path)
			return err
		}}
	if self, err := os.Executable(); err == nil {
		if digest, err := executableSHA(); err == nil {
			opts.Biv, opts.BivSHA256 = self, digest
		}
	}
	return opts
}
