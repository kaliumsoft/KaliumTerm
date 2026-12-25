package native

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strings"

	"kaliumterm/console"
)

const (
	// jumpFlag starts this program as the ProxyCommand of an ssh.
	jumpFlag = "-proxy-jump"
	// jumpsEnv holds the ssh arguments of each jump host as JSON, the one
	// connected to directly first.
	jumpsEnv = "KALIUMTERM_JUMPS"
	// hopEnv tells askpass which jump host an ssh logs in to, by its place
	// in the chain: ssh's prompts name only a user and address, which two
	// servers can share. It is not set for the destination.
	hopEnv = "KALIUMTERM_ASKPASS_HOP"
)

// jumpCommand is the ProxyCommand that connects through the jump hosts in
// jumpsEnv. ssh's own ProxyJump cannot log in to them with other keys,
// passwords and known hosts than the user's configuration has, and a chain
// of ssh commands would need its quotes and % nested for every host.
func jumpCommand() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	// ssh hands the command to the user's shell, on Windows to CreateProcess.
	quoted := "'" + strings.ReplaceAll(exe, "'", `'\''`) + "'"
	if runtime.GOOS == "windows" {
		quoted = `"` + exe + `"`
	}
	return strings.ReplaceAll(quoted, "%", "%%") + " " + jumpFlag + " %h %p", nil
}

// jumpArgs are the jump hosts' ssh arguments, for jumpsEnv. knownHosts is
// the file with KaliumTerm's known hosts.
func (options sessionOptions) jumpArgs(knownHosts string) (string, error) {
	var jumps [][]string
	for _, jump := range options.jumps {
		args := append(jump.knownHostsArgs(knownHosts), options.loginArgs()...)
		jumps = append(jumps, append(append(args, jump.sshArgs...), "--", jump.Destination))
	}
	raw, err := json.Marshal(jumps)
	return string(raw), err
}

// runJump is this program run by ssh as jumpCommand: it connects ssh to a
// host through the last jump host, itself reached through the ones before.
func runJump() bool {
	if len(os.Args) != 4 || os.Args[1] != jumpFlag {
		return false
	}
	var jumps [][]string
	if err := json.Unmarshal([]byte(os.Getenv(jumpsEnv)), &jumps); err != nil || len(jumps) == 0 {
		fmt.Fprintln(os.Stderr, "KaliumTerm: no jump host to connect through")
		os.Exit(255)
	}
	before, last := jumps[:len(jumps)-1], jumps[len(jumps)-1]
	args := []string{"-W", net.JoinHostPort(os.Args[2], os.Args[3])}
	if len(before) > 0 {
		proxy, err := jumpCommand()
		if err != nil {
			fmt.Fprintln(os.Stderr, "KaliumTerm:", err)
			os.Exit(255)
		}
		args = append(args, "-o", "ProxyCommand="+proxy)
	}
	raw, _ := json.Marshal(before)
	cmd := console.HideWindow(exec.Command("ssh", append(args, last...)...))
	cmd.Env = append(os.Environ(), jumpsEnv+"="+string(raw), fmt.Sprintf("%s=%d", hopEnv, len(before)))
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		os.Exit(255) // ssh said why
	}
	return true
}
