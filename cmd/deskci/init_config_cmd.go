package main

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/akashields/deskci/internal/server"
	"github.com/spf13/cobra"
)

func newInitConfigCmd() *cobra.Command {
	var dir, listenAddr string
	var openBrowser bool
	cmd := &cobra.Command{
		Use:     "init-config",
		Aliases: []string{"initial-config-ui"},
		Short:   "Open a local web wizard to create or edit deskci.config.yml and generate Windows Service commands",
		RunE: func(cmd *cobra.Command, args []string) error {
			if dir == "" {
				if wd, err := os.Getwd(); err == nil {
					dir = wd
				}
			}
			ln, err := net.Listen("tcp", listenAddr)
			if err != nil {
				return fmt.Errorf("listen %s: %w", listenAddr, err)
			}
			url := fmt.Sprintf("http://%s/?mode=init-config", ln.Addr().String())
			fmt.Printf("DeskCI Initial Config Wizard listening on %s\n", url)
			fmt.Printf("Target startup folder: %s\n", dir)
			fmt.Println("Press Ctrl+C to stop.")
			if openBrowser {
				go func() {
					time.Sleep(250 * time.Millisecond)
					openURL(url)
				}()
			}
			srv := &http.Server{Handler: server.NewInitConfigHandler(dir)}
			return srv.Serve(ln)
		},
	}
	cmd.Flags().StringVar(&dir, "dir", "", "Initial target startup folder for deskci.config.yml (defaults to current directory)")
	cmd.Flags().StringVar(&listenAddr, "listen", "127.0.0.1:0", "Address to bind the local config wizard UI")
	cmd.Flags().BoolVar(&openBrowser, "open", true, "Open the wizard automatically in the default browser")
	return cmd
}
