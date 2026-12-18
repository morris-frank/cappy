package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/morris-frank/cappy/internal/platform/cli"
)

func inWSL() bool {
	if runtime.GOOS != "linux" {
		return false
	}
	release, err := os.ReadFile("/proc/sys/kernel/osrelease")
	return err == nil && strings.Contains(strings.ToLower(string(release)), "microsoft")
}

// windowsPowerShell crosses WSL interop to the Windows browser, DPAPI and
// Task Scheduler. Only the fixed script enters argv; request data travels on stdin.
func windowsPowerShell(ctx context.Context, script, input string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	script = "$ErrorActionPreference = 'Stop'\n[Console]::InputEncoding = [Console]::OutputEncoding = [Text.UTF8Encoding]::new($false)\n" + script
	// Windows PowerShell's EncodedCommand expects UTF-16LE.
	encoded := make([]byte, 0, len(script)*2)
	for _, unit := range utf16.Encode([]rune(script)) {
		encoded = append(encoded, byte(unit), byte(unit>>8))
	}
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-EncodedCommand", base64.StdEncoding.EncodeToString(encoded))
	cmd.Stdin = strings.NewReader(input)
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if errors.Is(err, exec.ErrNotFound) {
		return "", cli.NewExitError(cli.ExitDependencyUnavailable, errors.New("cannot start Windows PowerShell; enable WSL Windows interop and put powershell.exe on PATH"))
	}
	return strings.TrimSpace(string(out)), err
}

func checkWSLLoopback(ctx context.Context, callback, state string) error {
	_, err := windowsPowerShell(ctx, `
$state = [Console]::In.ReadLine()
$url = [Console]::In.ReadToEnd()
for ($i = 0; $i -lt 5; $i++) {
	$request = [Net.HttpWebRequest]::Create($url)
	$request.Proxy = $null
	$request.Timeout = 1000
	$request.AllowAutoRedirect = $false
	try {
		$response = $request.GetResponse()
		try {
		if ([int]$response.StatusCode -eq 204 -and $response.Headers['X-Cappy-Callback-State'] -ceq $state) { exit 0 }
	}
		finally { $response.Dispose() }
	} catch [Net.WebException] {
		if ($_.Exception.Response) { $_.Exception.Response.Dispose() }
	}
	Start-Sleep -Milliseconds 250
}
exit 3
`, state+"\n"+callback)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 3 {
		return cli.NewExitError(cli.ExitDependencyUnavailable, errors.New("login: Windows could not reach the WSL loopback callback at 127.0.0.1; check WSL localhost forwarding and retry"))
	}
	if err != nil {
		return fmt.Errorf("login: check the Windows callback: %w", err)
	}
	return nil
}

func openWSLBrowser(ctx context.Context, address string) error {
	_, err := windowsPowerShell(ctx, `Start-Process -FilePath ([Console]::In.ReadToEnd())`, address)
	return err
}

type wslTokenStore struct{ key string }

func (s wslTokenStore) Read(ctx context.Context) (string, bool, error) {
	token, err := windowsPowerShell(ctx, wslCredential, s.key)
	if err != nil {
		return "", false, fmt.Errorf("read the Windows-protected sign-in: %w", err)
	}
	return token, token != "", nil
}

func (s wslTokenStore) Write(ctx context.Context, value string) error {
	_, err := windowsPowerShell(ctx, wslCredential, s.key+"\n"+value)
	if err != nil {
		return fmt.Errorf("save the Windows-protected sign-in: %w", err)
	}
	return nil
}

// Only DPAPI ciphertext is written to the Windows profile. The private pipe
// carries the plaintext, and credential operations never forward helper stderr.
const wslCredential = `
$key = [Console]::In.ReadLine()
$token = [Console]::In.ReadToEnd()
Add-Type -AssemblyName System.Security
$scope = [Security.Cryptography.DataProtectionScope]::CurrentUser
$profileDir = [Environment]::GetFolderPath('LocalApplicationData')
if (!$profileDir) { throw 'Windows user profile unavailable' }
$dir = Join-Path $profileDir 'Cappy'
$file = Join-Path $dir ($key + '.dpapi')
if (!$token) {
	try {
		$stream = [IO.File]::Open($file, 'Open', 'Read', 'Read, Delete')
	} catch {
		if ($_.Exception.InnerException -is [IO.FileNotFoundException] -or
			$_.Exception.InnerException -is [IO.DirectoryNotFoundException]) { exit 0 }
		throw
	}
	try {
		$buffer = [IO.MemoryStream]::new()
		$stream.CopyTo($buffer)
		$plain = [Security.Cryptography.ProtectedData]::Unprotect($buffer.ToArray(), $null, $scope)
		[Console]::Out.Write([Text.Encoding]::UTF8.GetString($plain))
	} finally { $stream.Dispose() }
	exit 0
}
$ciphertext = [Security.Cryptography.ProtectedData]::Protect([Text.Encoding]::UTF8.GetBytes($token), $null, $scope)
[void][IO.Directory]::CreateDirectory($dir)
$temp = Join-Path $dir ([Guid]::NewGuid().ToString('N') + '.tmp')
try {
	[IO.File]::WriteAllBytes($temp, $ciphertext)
	try { [IO.File]::Move($temp, $file) }
	catch {
		if (![IO.File]::Exists($file)) { throw }
		[IO.File]::Replace($temp, $file, [NullString]::Value)
	}
} finally { [IO.File]::Delete($temp) }
`

// linkWindowsVault makes the vault a folder in the Windows profile and root a
// link to it, so Windows apps (Claude desktop, Obsidian) open an ordinary
// path; they refuse or stall on \\wsl.localhost, which exists only while the
// WSL VM runs.
func linkWindowsVault(ctx context.Context, root string, out io.Writer) error {
	profile, err := windowsPowerShell(ctx, `[Console]::Out.Write([Environment]::GetFolderPath('UserProfile'))`, "")
	if err != nil || profile == "" {
		return fmt.Errorf("vault root: find the Windows profile folder: %w", err)
	}
	// wslpath is WSL's own answer to where a Windows drive is mounted.
	unix, err := exec.CommandContext(ctx, "wslpath", "-u", profile).Output()
	if err != nil {
		return fmt.Errorf("vault root: translate %s: %w", profile, err)
	}
	dir := filepath.Join(strings.TrimSpace(string(unix)), "vault")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	if err := checkWindowsModes(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(root), 0o750); err != nil {
		return err
	}
	if err := os.Symlink(dir, root); err != nil {
		return err
	}
	cli.Writef(out, "vault root: created %s (%s\\vault in Windows), linked from %s\n", dir, profile, root)
	return nil
}

// checkWindowsModes refuses a Windows drive WSL mounted without metadata,
// where every file reads as executable: the vault's sync commits what it sees
// and would push that mode to the whole team. Folders on WSL's own disk pass.
func checkWindowsModes(dir string) error {
	probe, err := os.CreateTemp(dir, ".cappy-mode-*")
	if err != nil {
		return fmt.Errorf("vault root: check file modes in %s: %w", dir, err)
	}
	info, statErr := probe.Stat()
	_ = probe.Close()
	_ = os.Remove(probe.Name())
	if statErr != nil {
		return fmt.Errorf("vault root: check file modes in %s: %w", dir, statErr)
	}
	if info.Mode().Perm()&0o111 == 0 {
		return nil
	}
	return cli.NewExitError(cli.ExitDependencyUnavailable, fmt.Errorf(
		"vault root: %s shows every file as executable, which the vault's sync would push to the team. "+
			"Add this to /etc/wsl.conf (sudo), run `wsl.exe --shutdown` from Windows, then rerun `cappy setup`:\n\n"+
			"[automount]\noptions = \"metadata,umask=22,fmask=11\"", dir))
}
