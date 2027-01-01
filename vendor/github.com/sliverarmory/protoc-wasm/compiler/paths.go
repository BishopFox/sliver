package compiler

import (
	"regexp"
	"strings"

	"github.com/tetratelabs/wazero"
)

// WASI sees POSIX paths. A raw drive colon in --go_out=C:/dir would be
// interpreted as the separator between plugin parameters and the output.
func windowsPaths(cwd string, args []string) (wazero.FSConfig, string, []string) {
	vol := strings.ToUpper(cwd[:2])
	mounts := wazero.NewFSConfig().WithDirMount(vol+"/", "/")
	drive := regexp.MustCompile(`(^|=|:|-I|@|-o)[a-zA-Z]:/`)
	translate := func(arg string) string {
		arg = strings.ReplaceAll(arg, `\`, "/")
		return drive.ReplaceAllStringFunc(arg, func(s string) string {
			prefix, d := s[:len(s)-3], strings.ToUpper(s[len(s)-3:len(s)-1])
			if d == vol {
				return prefix + "/"
			}
			mount := "/__drive_" + d[:1]
			mounts = mounts.WithDirMount(d+"/", mount)
			return prefix + mount + "/"
		})
	}
	paths := make([]string, len(args))
	for i, arg := range args {
		// Plugin executables are launched by Go on the host.
		if strings.HasPrefix(arg, "--plugin=") || (i > 0 && args[i-1] == "--plugin") ||
			strings.Contains(arg, "_opt=") || strings.Contains(arg, "_prefix=") {
			paths[i] = arg
		} else {
			paths[i] = translate(arg)
		}
	}
	return mounts, translate(cwd), paths
}
