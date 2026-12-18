package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"

	"github.com/morris-frank/cappy/internal/platform/cli"
)

type wslDesk struct {
	id, arguments string
}

func localWSLDesk() (wslDesk, error) {
	distro := os.Getenv("WSL_DISTRO_NAME")
	if distro == "" {
		return wslDesk{}, cli.NewExitError(cli.ExitDependencyUnavailable, errors.New("WSL_DISTRO_NAME is unavailable; run cappy from the WSL distribution you want to use"))
	}
	account, err := user.LookupId(fmt.Sprint(os.Getuid()))
	if err != nil {
		return wslDesk{}, fmt.Errorf("resolve the WSL user: %w", err)
	}
	exe, err := os.Executable()
	if err != nil {
		return wslDesk{}, err
	}
	live, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return wslDesk{}, err
	}
	id := sha256.Sum256([]byte(distro + "/" + account.Uid))
	args := "--distribution " + quoteWindowsArg(distro) + " --user " + quoteWindowsArg(account.Username) +
		" --cd ~ --exec " + quoteWindowsArg(live) + " watch"
	return wslDesk{id: fmt.Sprintf("%x", id[:12]), arguments: args}, nil
}

// quoteWindowsArg escapes one argument for the Windows executable's argv
// parser. The task runs wsl.exe directly, without Cmd or a Linux shell.
func quoteWindowsArg(arg string) string {
	var quoted strings.Builder
	quoted.WriteByte('"')
	backslashes := 0
	for _, r := range arg {
		if r == '\\' {
			backslashes++
			continue
		}
		if r == '"' {
			backslashes = 2*backslashes + 1
		}
		quoted.WriteString(strings.Repeat("\\", backslashes))
		backslashes = 0
		quoted.WriteRune(r)
	}
	quoted.WriteString(strings.Repeat("\\", 2*backslashes))
	quoted.WriteByte('"')
	return quoted.String()
}

func (s wslDesk) installed(ctx context.Context) (string, error) {
	return s.task(ctx, "status")
}

func (s wslDesk) install(ctx context.Context, out io.Writer) error {
	name, err := s.task(ctx, "install")
	if err != nil {
		return err
	}
	cli.Writef(out, "installed and requested start of Windows task %s, running cappy watch\n", name)
	return nil
}

func (s wslDesk) remove(ctx context.Context, out io.Writer) error {
	name, err := s.task(ctx, "remove")
	if err != nil {
		return err
	}
	cli.Writef(out, "removed Windows task %s\n", name)
	return nil
}

func (s wslDesk) task(ctx context.Context, operation string) (string, error) {
	input, err := json.Marshal(struct{ Operation, ID, Arguments string }{operation, s.id, s.arguments})
	if err != nil {
		return "", err
	}
	name, err := windowsPowerShell(ctx, wslWatchTask, string(input))
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		// This helper receives only the login task definition, no credentials.
		err = fmt.Errorf("%w: %s", err, strings.TrimSpace(string(exit.Stderr)))
	}
	if err != nil {
		return "", fmt.Errorf("manage the Windows Task Scheduler task: %w", err)
	}
	return name, nil
}

const wslWatchTask = `
$spec = [Console]::In.ReadToEnd() | ConvertFrom-Json
$sid = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
$name = 'Cappy Watch ' + $sid + ' ' + $spec.ID
$scheduler = New-Object -ComObject 'Schedule.Service'
$scheduler.Connect()
$folder = $scheduler.GetFolder('\')
$task = $folder.GetTasks(1) | Where-Object { $_.Name -eq $name }
if ($spec.Operation -eq 'status') {
	if ($task) { [Console]::Out.Write($name) }
	exit 0
}
if ($spec.Operation -eq 'remove') {
	if ($task) {
		if ($task.State -eq 4 -or $task.State -eq 2) { $task.Stop(0) }
		$folder.DeleteTask($name, 0)
	}
	[Console]::Out.Write($name)
	exit 0
}

# InteractiveToken uses this user's Windows session and DPAPI profile.
$definition = $scheduler.NewTask(0)
$definition.Principal.UserId = $sid
$definition.Principal.LogonType = 3
$trigger = $definition.Triggers.Create(9)  # logon
$trigger.UserId = $sid
$definition.Settings.ExecutionTimeLimit = 'PT0S'
$definition.Settings.RestartInterval = 'PT1M'
$definition.Settings.RestartCount = 999  # the scheduler's maximum
$definition.Settings.MultipleInstances = 2  # ignore a new start
$definition.Settings.DisallowStartIfOnBatteries = $false
$definition.Settings.StopIfGoingOnBatteries = $false
$action = $definition.Actions.Create(0)  # exec
# A headless console keeps wsl.exe from opening a window that closing would stop.
$action.Path = Join-Path ([Environment]::SystemDirectory) 'conhost.exe'
$action.Arguments = '--headless "' + (Join-Path ([Environment]::SystemDirectory) 'wsl.exe') + '" ' + $spec.Arguments

if ($task -and ($task.State -eq 4 -or $task.State -eq 2)) {
	$previous = $task.Definition.Actions.Item(1)
	if ($previous.Path -ne $action.Path -or $previous.Arguments -cne $action.Arguments) { $task.Stop(0) }
}
# Null user and password: an empty-string password makes the scheduler attempt
# a password logon, which fails with 0x8007052E. The principal above applies.
$task = $folder.RegisterTaskDefinition($name, $definition, 6, $null, $null, 3, $null)
if ($task.State -ne 4) { [void]$task.Run($null) }
[Console]::Out.Write($name)
`
