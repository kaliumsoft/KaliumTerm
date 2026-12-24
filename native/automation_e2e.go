//go:build e2e

package native

// Builds tagged e2e can be driven from outside by MyGo's automation plugin
// when MYGO_AUTOMATION names a socket; release builds leave it out.
import _ "github.com/egoist/mygo/plugins/automation"
