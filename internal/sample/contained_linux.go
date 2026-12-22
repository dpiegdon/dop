package sample

import (
	"errors"
	"io"
	"os"
	"path"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

const (
	// maxContainedLinks bounds the symlinks followed at the end of a path.
	maxContainedLinks = 8

	// maxAddress bounds how much of a sysfs address file is read, in bytes.
	maxAddress = 64
)

var errNotRegular = errors.New("not a regular file")

// readContained reads at most limit bytes of the regular file rel below
// dir, a container's root directory. The container controls everything
// below dir: symlinks are resolved inside it, and a FIFO or device node
// is refused without being opened.
func readContained(dir, rel string, limit int64) ([]byte, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	for range maxContainedLinks {
		data, target, err := readContainedFile(root, rel, limit)
		if err != nil || target == "" {
			return data, err
		}
		if strings.HasPrefix(target, "/") {
			rel = strings.TrimLeft(target, "/")
		} else {
			rel = path.Join(path.Dir(rel), target)
		}
	}
	return nil, &os.PathError{Op: "open", Path: rel, Err: unix.ELOOP}
}

// readContainedFile reads rel, or returns the target if rel is a symlink.
func readContainedFile(root *os.Root, rel string, limit int64) (data []byte, target string, err error) {
	// O_PATH opens nothing but the name: no device or FIFO side effects.
	handle, err := root.OpenFile(rel, unix.O_PATH, 0)
	if err != nil {
		return nil, "", err
	}
	defer handle.Close()
	fi, err := handle.Stat()
	switch {
	case err != nil:
		return nil, "", err
	case fi.Mode()&os.ModeSymlink != 0:
		target, err = root.Readlink(rel)
		return nil, target, err
	case !fi.Mode().IsRegular():
		return nil, "", &os.PathError{Op: "open", Path: rel, Err: errNotRegular}
	}
	// Reopening through the handle reaches the file that was checked.
	f, err := os.OpenFile("/proc/self/fd/"+strconv.Itoa(int(handle.Fd())), os.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, "", err
	}
	defer f.Close()
	data, err = io.ReadAll(io.LimitReader(f, limit))
	return data, "", err
}
