//go:build windows

package server

import (
	"fmt"
	"os/exec"
	"strings"
)

func pickFolderNative(initialDir, title string) (string, bool, error) {
	if title == "" {
		title = "Select Folder"
	}
	esc := func(s string) string { return strings.ReplaceAll(s, `'`, `''`) }
	script := fmt.Sprintf(`
Add-Type -AssemblyName System.Windows.Forms
$dlg = New-Object System.Windows.Forms.FolderBrowserDialog
$dlg.Description = '%s'
$dlg.ShowNewFolderButton = $true
$initial = '%s'
if ($initial -and (Test-Path $initial)) { $dlg.SelectedPath = $initial }
$owner = New-Object System.Windows.Forms.Form
$owner.TopMost = $true
$res = $dlg.ShowDialog($owner)
$owner.Dispose()
if ($res -eq [System.Windows.Forms.DialogResult]::OK) { Write-Output $dlg.SelectedPath }
`, esc(title), esc(initialDir))

	out, err := exec.Command("powershell", "-NoProfile", "-STA", "-Command", script).Output()
	if err != nil {
		return "", false, err
	}
	p := strings.TrimSpace(string(out))
	if p == "" {
		return "", true, nil
	}
	return p, false, nil
}

func pickFileNative(initialDir, title, filter string) (string, bool, error) {
	if title == "" {
		title = "Select File"
	}
	if filter == "" {
		filter = "All files (*.*)|*.*"
	}
	esc := func(s string) string { return strings.ReplaceAll(s, `'`, `''`) }
	script := fmt.Sprintf(`
Add-Type -AssemblyName System.Windows.Forms
$dlg = New-Object System.Windows.Forms.OpenFileDialog
$dlg.Title = '%s'
$dlg.Filter = '%s'
$initial = '%s'
if ($initial -and (Test-Path $initial)) { $dlg.InitialDirectory = $initial }
$owner = New-Object System.Windows.Forms.Form
$owner.TopMost = $true
$res = $dlg.ShowDialog($owner)
$owner.Dispose()
if ($res -eq [System.Windows.Forms.DialogResult]::OK) { Write-Output $dlg.FileName }
`, esc(title), esc(filter), esc(initialDir))

	out, err := exec.Command("powershell", "-NoProfile", "-STA", "-Command", script).Output()
	if err != nil {
		return "", false, err
	}
	p := strings.TrimSpace(string(out))
	if p == "" {
		return "", true, nil
	}
	return p, false, nil
}
