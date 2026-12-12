package protocol

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
)

type ApprovalPairParams struct {
	Workspace string `json:"workspace"`
	Turn      TurnID `json:"turn,omitempty"`
	ID        string `json:"id,omitempty"`
}

type ApprovalPairResult struct {
	Challenge string           `json:"challenge"`
	Workspace string           `json:"workspace"`
	Revision  uint64           `json:"revision,omitempty"`
	SHA256    string           `json:"sha256,omitempty"`
	Class     string           `json:"class,omitempty"`
	Targets   []ApprovalTarget `json:"targets,omitempty"`
}

type ApprovalTarget struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
	Count int    `json:"count,omitempty"`
}

func PairingResponse(challenge, workspace, capability string) string {
	m := hmac.New(sha256.New, []byte(capability))
	m.Write([]byte("biv/1 decision pairing\x00" + challenge + "\x00" + workspace))
	return "decision:" + challenge + ":" + hex.EncodeToString(m.Sum(nil))
}
