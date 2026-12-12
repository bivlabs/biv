package credentials

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"syscall"
)

func replaceRecord(ctx context.Context, root *os.Root, name string, data []byte) (err error) {
	temp := ".pending-" + rand.Text()
	f, err := root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return failure("create encrypted temporary record", err)
	}
	closed, renamed := false, false
	defer func() {
		if !closed {
			closeInto(&err, f)
		}
		if !renamed {
			err = errors.Join(err, failure("remove encrypted temporary record", root.Remove(temp)))
		}
	}()
	if err := f.Chmod(0600); err != nil {
		return failure("set encrypted record permissions", err)
	}
	if _, err := f.Write(data); err != nil {
		return failure("write encrypted record", err)
	}
	if err := f.Sync(); err != nil {
		return failure("sync encrypted record", err)
	}
	closed = true
	if err := f.Close(); err != nil {
		return failure("close encrypted record", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := root.Rename(temp, name); err != nil {
		return failure("replace encrypted record", err)
	}
	renamed = true
	return syncDirectory(root)
}
