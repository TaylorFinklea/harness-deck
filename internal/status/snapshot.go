package status

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"
)

const MaxBytes = 64 << 10

// Fingerprint compares the exact board bytes, including same-day edits.
func Fingerprint(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

// ReadBoard reads only a bounded regular file under the pinned project.
func ReadBoard(project *os.Root) ([]byte, error) {
	f, err := project.OpenFile(Path("."), os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !fi.Mode().IsRegular() || !ok || st.Nlink != 1 {
		return nil, errors.New("unsafe STATUS.md")
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxBytes {
		return nil, errors.New("oversized STATUS.md")
	}
	return data, nil
}

// CheckedFingerprint only accepts a valid board.
func CheckedFingerprint(project *os.Root) (string, error) {
	data, err := ReadBoard(project)
	if err != nil {
		return "", err
	}
	if _, problems := Parse(data); len(problems) > 0 {
		return "", errors.New("invalid STATUS.md, run hdeck status check")
	}
	return Fingerprint(data), nil
}
