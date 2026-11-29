//go:build windows

package appwindow

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

// Close sends WM_CLOSE through CloseMainWindow to the dedicated Edge app
// window. A normal browser visiting the same URL has a different profile.
func Close(profile, appURL string) error {
	if !filepath.IsAbs(profile) || appURL == "" {
		return errors.New("관리창 프로필 경로를 확인할 수 없습니다")
	}
	const script = `$ErrorActionPreference='Stop'
$p=[regex]::Escape($env:GSC_WINDOW_PROFILE)
$profileToken='(?i)(?:^|\s)(?:"--user-data-dir='+$p+'"|--user-data-dir="'+$p+'"'
if ($env:GSC_WINDOW_PROFILE -notmatch '\s') { $profileToken+='|--user-data-dir='+$p }
$profileToken+=')(?=$|\s)'
$urlToken='(?i)(?:^|\s)"?--app='+[regex]::Escape($env:GSC_WINDOW_URL)+'(?:/[^\s"]*)?"?(?=$|\s)'
function Roots { @(Get-CimInstance Win32_Process -Filter "Name='msedge.exe'" | Where-Object {$_.CommandLine -match $profileToken -and $_.CommandLine -match $urlToken}) }
foreach($row in @(Roots)){
  $proc=Get-Process -Id $row.ProcessId -ErrorAction SilentlyContinue
  if($null -ne $proc -and $row.CreationDate -and [Math]::Abs(($proc.StartTime-$row.CreationDate).TotalMilliseconds) -lt 2 -and $proc.MainWindowHandle -ne 0){
    [void]$proc.CloseMainWindow()
  }
}
$until=[DateTime]::UtcNow.AddSeconds(5)
do { if(@(Roots).Count -eq 0){exit 0}; Start-Sleep -Milliseconds 150 } while([DateTime]::UtcNow -lt $until)
exit 17`
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ps := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	cmd := exec.CommandContext(ctx, ps, "-NoProfile", "-NonInteractive", "-Command", script)
	cmd.Env = append(os.Environ(), "GSC_WINDOW_PROFILE="+profile, "GSC_WINDOW_URL="+appURL)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	if err := cmd.Run(); err != nil {
		return errors.New("관리창 종료를 확인하지 못했습니다. 해당 창을 닫고 다시 시도하세요")
	}
	return nil
}
