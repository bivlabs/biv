package evidence

import (
	"context"
	"os"
)

type RootIdentity struct {
	info os.FileInfo
}

func (identity RootIdentity) Same(other RootIdentity) bool {
	return identity.info != nil && other.info != nil && os.SameFile(identity.info, other.info)
}

func (identity RootIdentity) Matches(info os.FileInfo) bool {
	return identity.info != nil && info != nil && os.SameFile(identity.info, info)
}

func CaptureBound(ctx context.Context, workspace string, scope Scope, store string) (Observation, RootIdentity, error) {
	return captureBound(ctx, workspace, scope, false, store)
}
