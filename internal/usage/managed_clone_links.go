package usage

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

type analyticsLinkResolver func(string, string) (string, error)

// resolveAnalyticsLink walks metadata only through the original held source
// root. Every directory open is nofollow; an absolute target outside either
// spelling of that original root is rejected before looking at its target.
func resolveAnalyticsLink(root *os.File, canonical, alias, parent, link string) (string, error) {
	components := func(path string) ([]string, error) {
		if filepath.IsAbs(path) {
			// Strip only a literal validated root prefix. filepath.Rel/Clean
			// would erase '..' BEFORE symlink expansion and bind wrong data.
			for _, root := range []string{canonical, alias} {
				if path == root {
					return nil, nil
				}
				prefix := root + string(os.PathSeparator)
				if strings.HasPrefix(path, prefix) {
					return strings.Split(path[len(prefix):], string(os.PathSeparator)), nil
				}
			}
			return nil, errors.New("analytics link escapes original source root")
		}
		return strings.Split(path, string(os.PathSeparator)), nil
	}
	todo, err := components(link)
	if err != nil {
		return "", err
	}
	var stack []string
	if !filepath.IsAbs(link) && parent != "" {
		stack = strings.Split(parent, string(os.PathSeparator))
	}
	links := 0
	for len(todo) > 0 {
		component := todo[0]
		todo = todo[1:]
		switch component {
		case "", ".":
			continue
		case "..":
			if len(stack) == 0 {
				return "", errors.New("analytics relative link escapes original root")
			}
			stack = stack[:len(stack)-1]
			continue
		}
		parentFD, err := openAnalyticsLinkParent(int(root.Fd()), stack)
		if err != nil {
			return "", err
		}
		var info unix.Stat_t
		err = unix.Fstatat(parentFD, component, &info, unix.AT_SYMLINK_NOFOLLOW)
		if err != nil {
			_ = unix.Close(parentFD)
			return "", err
		}
		if info.Mode&unix.S_IFMT == unix.S_IFLNK {
			links++
			if links > 40 {
				_ = unix.Close(parentFD)
				return "", errors.New("analytics link chain exceeds bounded traversal")
			}
			var text [4096]byte
			n, e := unix.Readlinkat(parentFD, component, text[:])
			_ = unix.Close(parentFD)
			if e != nil {
				return "", e
			}
			if n == len(text) {
				return "", errors.New("analytics link target exceeds bounded path size")
			}
			next := string(text[:n])
			parts, e := components(next)
			if e != nil {
				return "", e
			}
			if filepath.IsAbs(next) {
				stack = nil
			}
			todo = append(parts, todo...)
			continue
		}
		_ = unix.Close(parentFD)
		if len(todo) > 0 && info.Mode&unix.S_IFMT != unix.S_IFDIR {
			return "", errors.New("analytics link traverses a non-directory")
		}
		stack = append(stack, component)
	}
	if len(stack) == 0 {
		return ".", nil
	}
	return filepath.Join(stack...), nil
}
func openAnalyticsLinkParent(root int, parts []string) (int, error) {
	fd, err := unix.Openat(root, ".", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	for _, part := range parts {
		next, e := unix.Openat(fd, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		_ = unix.Close(fd)
		if e != nil {
			return -1, e
		}
		fd = next
	}
	return fd, nil
}
