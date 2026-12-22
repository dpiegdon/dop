package sample

import (
	"bytes"
	"math"
	"path/filepath"
	"strconv"
	"time"
)

const (
	// maxPasswd bounds how much of a passwd file is read, in bytes.
	maxPasswd = 1 << 20

	// passwdInterval is the shortest gap between attempts to read a
	// container's passwd file.
	passwdInterval = time.Minute
)

// userState caches the user names of one container.
type userState struct {
	tried  bool
	at     time.Time      // last attempt to read the file
	names  map[int]string // nil if the file is not readable
	denied bool           // not readable for lack of permission
}

// lookup returns the user names by UID of the container with init process
// pid. The result must not be modified.
func (u *userState) lookup(now time.Time, procRoot string, pid int) map[int]string {
	if u.tried && now.Sub(u.at) < passwdInterval {
		return u.names
	}
	u.tried, u.at, u.names = true, now, nil
	data, err := readContained(filepath.Join(procRoot, strconv.Itoa(pid), "root"), "etc/passwd", maxPasswd)
	if u.denied = denied(err); err == nil {
		u.names = parsePasswd(data)
	}
	return u.names
}

// parsePasswd returns the user names by UID; the first entry for a UID wins.
// Lines without a name or a terminated numeric UID field are skipped.
func parsePasswd(data []byte) map[int]string {
	names := map[int]string{}
	for line := range bytes.SplitSeq(data, []byte("\n")) {
		name, rest, _ := bytes.Cut(line, []byte(":"))
		_, rest, _ = bytes.Cut(rest, []byte(":"))
		field, _, terminated := bytes.Cut(rest, []byte(":"))
		uid, ok := parseUint(field)
		if len(name) == 0 || !terminated || !ok || uid > math.MaxUint32 {
			continue
		}
		if _, dup := names[int(uid)]; !dup {
			names[int(uid)] = string(name)
		}
	}
	return names
}
