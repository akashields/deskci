package main

import (
	"archive/zip"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
)

func resolveArtifactRunID(serverURL, runArg string) (string, error) {
	runArg = strings.TrimSpace(runArg)
	if runArg != "" && !strings.EqualFold(runArg, "latest") {
		return runArg, nil
	}
	resp, err := http.Get(strings.TrimRight(serverURL, "/") + "/api/runs?limit=1")
	if err != nil {
		return "", fmt.Errorf("fetch latest run: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("fetch latest run HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	var runs []struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&runs); err != nil {
		return "", fmt.Errorf("decode runs: %w", err)
	}
	if len(runs) == 0 {
		return "", fmt.Errorf("no runs found on %s", serverURL)
	}
	return runs[0].ID, nil
}

func newArtifactsCmd() *cobra.Command {
	var serverURL, runID, name string
	cmd := &cobra.Command{
		Use:   "artifacts",
		Short: "List or download published build artifacts from a DeskCI run",
	}
	cmd.PersistentFlags().StringVar(&serverURL, "server", "http://127.0.0.1:5050", "DeskCI orchestrator URL")
	cmd.PersistentFlags().StringVar(&runID, "run", "latest", "Run ID (or 'latest')")
	cmd.PersistentFlags().StringVar(&name, "name", "", "Optional artifact name filter (e.g. nupkg, publish)")

	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List artifacts published by a run",
		RunE: func(cmd *cobra.Command, args []string) error {
			rid, err := resolveArtifactRunID(serverURL, runID)
			if err != nil {
				return err
			}
			u := strings.TrimRight(serverURL, "/") + "/api/runs/" + url.PathEscape(rid) + "/artifacts"
			if name != "" {
				u += "?name=" + url.QueryEscape(name)
			}
			resp, err := http.Get(u)
			if err != nil {
				return err
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				b, _ := io.ReadAll(resp.Body)
				return fmt.Errorf("list artifacts HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
			}
			var items []struct {
				Name string `json:"name"`
				Path string `json:"path"`
				Size int64  `json:"size"`
			}
			if err := json.NewDecoder(resp.Body).Decode(&items); err != nil {
				return err
			}
			if len(items) == 0 {
				fmt.Printf("No artifacts found for run %s.\n", rid)
				return nil
			}
			for _, it := range items {
				fmt.Printf("%-14s %9.1f KB  %s\n", it.Name, float64(it.Size)/1024.0, it.Path)
			}
			return nil
		},
	}

	var outDir string
	dlCmd := &cobra.Command{
		Use:   "download",
		Short: "Download and extract run artifacts into a local directory",
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(outDir) == "" {
				return fmt.Errorf("--out is required")
			}
			rid, err := resolveArtifactRunID(serverURL, runID)
			if err != nil {
				return err
			}
			u := strings.TrimRight(serverURL, "/") + "/api/runs/" + url.PathEscape(rid) + "/artifacts/download"
			if name != "" {
				u += "?name=" + url.QueryEscape(name)
			}
			resp, err := http.Get(u)
			if err != nil {
				return err
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				b, _ := io.ReadAll(resp.Body)
				return fmt.Errorf("download artifacts HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
			}
			tmpFile, err := os.CreateTemp("", "deskci-artifacts-*.zip")
			if err != nil {
				return err
			}
			tmpPath := tmpFile.Name()
			defer os.Remove(tmpPath)
			if _, err := io.Copy(tmpFile, resp.Body); err != nil {
				tmpFile.Close()
				return err
			}
			tmpFile.Close()

			absOut, err := filepath.Abs(outDir)
			if err != nil {
				return err
			}
			if err := os.MkdirAll(absOut, 0o755); err != nil {
				return err
			}
			zr, err := zip.OpenReader(tmpPath)
			if err != nil {
				return err
			}
			defer zr.Close()
			extracted := 0
			for _, f := range zr.File {
				if f.FileInfo().IsDir() {
					continue
				}
				target := filepath.Clean(filepath.Join(absOut, filepath.FromSlash(f.Name)))
				if !strings.HasPrefix(strings.ToLower(target), strings.ToLower(absOut)+string(os.PathSeparator)) {
					continue
				}
				if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
					return err
				}
				rc, err := f.Open()
				if err != nil {
					return err
				}
				out, err := os.Create(target)
				if err != nil {
					rc.Close()
					return err
				}
				_, copyErr := io.Copy(out, rc)
				rc.Close()
				out.Close()
				if copyErr != nil {
					return copyErr
				}
				extracted++
			}
			fmt.Printf("Extracted %d artifact file(s) from run %s to %s\n", extracted, rid, absOut)
			return nil
		},
	}
	dlCmd.Flags().StringVarP(&outDir, "out", "o", "", "Destination directory for extracted artifacts")

	cmd.AddCommand(listCmd, dlCmd)
	return cmd
}
