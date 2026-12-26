package main

import (
	"os"

	"github.com/cloudflare/cloudflared/cmd/cloudflared/cliutil"
	"github.com/cloudflare/cloudflared/cmd/cloudflared/tunnel"
	"github.com/urfave/cli/v2"
)

const tunnelArg = "-tunnel-child"

// tunnelChild is what this program does when it starts itself to carry the
// tunnel. A separate process keeps Cloudflare's code, its memory and any crash
// out of the main one.
func tunnelChild(config, origin string) {
	tunnel.Init(cliutil.GetBuildInfo("", "embedded"), make(chan struct{}))
	app := &cli.App{Name: "abeam", Commands: tunnel.Commands()}
	// Without its own config it would pick up one the user has for cloudflared.
	err := app.Run([]string{"abeam", "tunnel", "--config", config, "--no-autoupdate", "--metrics", "127.0.0.1:0", "--url", origin})
	if err != nil {
		os.Stderr.WriteString("ERR " + err.Error() + "\n")
		os.Exit(1)
	}
}
