# Exercise the original three task identities only on a new hosted Windows machine.
param([Parameter(Mandatory=$true)][string]$Manager)
$ErrorActionPreference = 'Stop'
if ($env:GITHUB_ACTIONS -ne 'true' -or $env:RUNNER_ENVIRONMENT -ne 'github-hosted' -or $env:RUNNER_OS -ne 'Windows') {
    throw 'Requires a disposable GitHub-hosted Windows runner.'
}
[void][Reflection.Assembly]::LoadFrom((Resolve-Path -LiteralPath $Manager).Path)
$data = Join-Path ([Environment]::GetFolderPath('CommonApplicationData')) 'GeumyiServerCenter'
if (Test-Path -LiteralPath $data) { throw 'Existing GSC data must not be used by this test.' }
$lanes = 'wild','playground','other'
$names = @($lanes | ForEach-Object { "Geumyi Day10 Velocity $_" })
$scheduler = New-Object -ComObject Schedule.Service
$scheduler.Connect()
$folder = $scheduler.GetFolder('\')
if (@($folder.GetTasks(1) | Where-Object { $_.Name -in $names }).Count) { throw 'Existing Day10 task.' }
$java = (Get-Item -LiteralPath (Join-Path $env:JAVA_HOME_17_X64 'bin/java.exe')).FullName
$base = Join-Path $data 'Network\FourServer'
$made = [Collections.Generic.List[string]]::new()
$files = [Collections.Generic.List[string]]::new()
$original = @{}
$descriptors = @{}
try {
    foreach ($lane in $lanes) {
        $name = "Geumyi Day10 Velocity $lane"
        $directory = [IO.Directory]::CreateDirectory((Join-Path $base $lane)).FullName
        foreach ($asset in 'velocity.jar','velocity.toml') {
            $path = Join-Path $directory $asset
            [IO.File]::WriteAllText($path, 'Inert test data')
            $files.Add($path)
        }
        $action = New-ScheduledTaskAction -Execute $java -Argument '-Xms256M -Xmx512M -jar velocity.jar' -WorkingDirectory $directory
        $trigger = New-ScheduledTaskTrigger -AtStartup
        $principal = New-ScheduledTaskPrincipal -UserId SYSTEM -LogonType ServiceAccount -RunLevel Highest
        $settings = New-ScheduledTaskSettingsSet -RestartCount 999 -RestartInterval (New-TimeSpan -Minutes 1) -ExecutionTimeLimit ([TimeSpan]::Zero) -StartWhenAvailable
        Register-ScheduledTask -TaskName $name -Action $action -Trigger $trigger -Principal $principal -Settings $settings | Out-Null
        $made.Add($name)
        $task = $folder.GetTask($name)
        $original[$name] = ([xml]$task.Xml).OuterXml
        $descriptors[$name] = $task.GetSecurityDescriptor(7)
    }
    $system = [GmsMode.WindowsEntries]::new([string[]]@($data))
    $notes = [Collections.Generic.List[string]]::new()
    $selected = @($system.Scan($notes) | Where-Object { $_.Kind -eq 'Task' -and $_.Id.TrimStart('\') -in $names -and $_.Eligible })
    if ($selected.Count -ne 3) { throw ("Discovered {0}/3 Day10 tasks. {1}" -f $selected.Count, ($notes -match 'Day10' -join ', ')) }
    foreach ($entry in $selected) { $system.Write($entry,$entry.After) }
    # New adapter and fresh COM reads verify that the registered policy persisted.
    $fresh = [GmsMode.WindowsEntries]::new([string[]]@($data))
    foreach ($entry in $selected) {
        $name = $entry.Id.TrimStart('\')
        $task = $folder.GetTask($name)
        if ($fresh.Read($entry) -cne $entry.After -or !$task.Enabled -or $task.Definition.Triggers.Item(1).Enabled -or
            !$task.Definition.Settings.AllowDemandStart -or $task.GetSecurityDescriptor(7) -cne $descriptors[$name]) { throw "Manual mode verification failed for $name" }
        $fresh.Write($entry,$entry.Before)
        $task = $folder.GetTask($name)
        if (([xml]$task.Xml).OuterXml -cne $original[$name] -or $task.GetSecurityDescriptor(7) -cne $descriptors[$name]) { throw "Task XML or ACL changed for $name" }
    }
    Write-Output 'DAY10_THREE_RELATIVE_JAR_TASKS_AND_XML_ACL_ROUNDTRIP_PASS'
} finally {
    foreach ($name in $made) { Unregister-ScheduledTask -TaskPath '\' -TaskName $name -Confirm:$false }
    foreach ($file in $files) { [IO.File]::Delete($file) }
    foreach ($dir in @($lanes | ForEach-Object { Join-Path $base $_ }) + @($base,(Join-Path $data 'Network'),$data)) {
        if ([IO.Directory]::Exists($dir)) { [IO.Directory]::Delete($dir,$false) }
    }
}
