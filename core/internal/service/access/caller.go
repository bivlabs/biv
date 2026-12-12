package access

import (
	"fmt"

	"github.com/bivlabs/biv/core/internal/control"
	"github.com/bivlabs/biv/core/internal/core"
)

func Caller(p control.Principal) string {
	if p.IsOperator() {
		return ""
	}
	return p.Descriptor().ID
}

func OwnsTask(p control.Principal, client string) bool {
	if p.IsOperator() {
		return client == ""
	}
	return p.SameTaskRegistration(client)
}

func StampClient(p control.Principal, id *string) error {
	caller := Caller(p)
	if *id != "" && *id != caller {
		return fmt.Errorf("%w: client_id must be the caller's own", core.ErrInvalid)
	}
	*id = caller
	return nil
}

func StampRequest(p control.Principal, request *core.Request) error {
	if err := StampClient(p, &request.ClientID); err != nil {
		return err
	}
	request.AgentClient = p.Valid() && !p.IsOperator() && !p.OwnerScope()
	return nil
}

func OwnerClient(p control.Principal) bool {
	return p.Valid() && !p.IsOperator() && p.OwnerScope()
}

func OwnerInput(p control.Principal, input any) error {
	declared := false
	switch value := input.(type) {
	case *core.Request:
		declared = value.OwnerInput != nil || value.IdentityDefault != ""
	case *core.Instruction:
		declared = value.OwnerInput != nil
	case *core.GoalChange:
		declared = value.OwnerInput != nil
	case *core.QueueChange:
		declared = value.Request != nil && (value.Request.OwnerInput != nil || value.Request.IdentityDefault != "")
	case *core.EraseRequest:
		declared = value.OwnerInput != nil
	case *core.RecoveryReleaseRequest:
		declared = value.OwnerInput != nil
	case *core.GoalSpec:
		if value.Template.OwnerInput != nil {
			return control.ErrForbidden
		}
		declared = value.Template.IdentityDefault != ""
	}
	if declared && !OwnerClient(p) {
		return control.ErrForbidden
	}
	return nil
}
