package release

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

func inspectArchive(ctx context.Context, archive, expectedHash, team, module string, inspector Inspector, e *Entry) (err error) {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	dir, err := os.MkdirTemp("", "biv-inventory-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()

	h := sha256.New()
	stream := io.TeeReader(f, h)
	reason, err := unpack(ctx, stream, dir, e)
	if err != nil {
		return err
	}
	pos, err := f.Seek(0, io.SeekCurrent)
	if err != nil {
		return err
	}
	n, err := io.Copy(io.Discard, stream)
	if err != nil {
		return err
	}
	e.Size, e.ArchiveSHA256 = n+pos, hex.EncodeToString(h.Sum(nil))
	if reason != OK {
		e.Reason = reason
		return nil
	}
	member := filepath.Join(dir, e.Member)
	e.MemberSHA256, _, err = hashFile(member)
	if err != nil {
		return err
	}
	if reason := identity(member, module, e); reason != OK {
		e.Reason = reason
		return nil
	}
	sig, err := inspector.Inspect(ctx, member)
	if err != nil {
		return err
	}
	e.Signature = &sig
	switch {
	case e.Architecture != e.Target:
		e.Reason = WrongArch
	case expectedHash == "":
		e.Reason = MissingChecksum
	case expectedHash != e.ArchiveSHA256:
		e.Reason = ChecksumMismatch
	default:
		e.Reason = signer(sig, e.Program, team)
	}
	if e.Reason == OK {
		e.Class = Release
	}
	return nil
}

func signer(sig Signature, program, team string) Reason {
	switch {
	case len(sig.Authorities) == 0:
		return Unsigned
	case !sig.Intact:
		return InvalidSignature
	case !sig.DeveloperID || sig.TeamID != team || !strings.HasPrefix(sig.Authorities[0], "Developer ID Application: "):
		return WrongSigner
	case sig.Identifier != program:
		return InvalidIdentity
	case !sig.HardenedRuntime:
		return NoHardenedRuntime
	}
	return OK
}

func unpack(ctx context.Context, source io.Reader, dir string, e *Entry) (Reason, error) {
	gz, err := gzip.NewReader(source)
	if err != nil {
		return InvalidArchive, nil
	}
	defer gz.Close()
	raw := &io.LimitedReader{R: gz, N: (512 << 20) + 1}
	tr := tar.NewReader(raw)
	want := e.Program
	seen := make(map[string]bool)
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil || len(seen) >= 10000 {
			return InvalidArchive, nil
		}
		name := h.Name
		if h.Typeflag == tar.TypeDir {
			name = strings.TrimSuffix(name, "/")
		}
		if !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "\\:\x00") || seen[strings.ToLower(name)] {
			return InvalidArchive, nil
		}
		seen[strings.ToLower(name)] = true
		if name != want {
			return MissingMember, nil
		}
		dest := filepath.Join(dir, name)
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(dest, 0700); err != nil {
				return "", err
			}
		case tar.TypeReg, tar.TypeRegA:
			if h.Size >= raw.N {
				return InvalidArchive, nil
			}
			if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
				return "", err
			}
			out, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600|h.FileInfo().Mode().Perm()&0111)
			if err != nil {
				return "", err
			}
			_, copyErr := io.Copy(out, tr)
			if err := out.Close(); err != nil {
				return "", err
			}
			if copyErr != nil {
				var pathErr *os.PathError
				if errors.As(copyErr, &pathErr) {
					return "", copyErr
				}
				return InvalidArchive, nil
			}
			if name == want {
				e.Member = name
			}
		default:
			return InvalidArchive, nil
		}
	}
	if _, err := io.Copy(io.Discard, raw); err != nil || raw.N == 0 {
		return InvalidArchive, nil
	}
	if e.Member == "" {
		return MissingMember, nil
	}
	return OK, nil
}
