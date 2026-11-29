# An isolated Actions VM is discarded after this test. Never invoke on an operator PC.
param([Parameter(Mandatory=$true)][string]$PackageDir)
$ErrorActionPreference = 'Stop'
if ($env:GITHUB_ACTIONS -ne 'true' -or $env:RUNNER_OS -ne 'Windows' -or
    $env:RUNNER_ENVIRONMENT -ne 'github-hosted' -or !$env:RUNNER_TEMP) { throw 'Requires a disposable hosted Windows runner.' }
$identity = [Security.Principal.WindowsIdentity]::GetCurrent()
if (!([Security.Principal.WindowsPrincipal]::new($identity)).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    throw 'Disposable Windows administrator required.'
}
$package = (Resolve-Path -LiteralPath $PackageDir).Path
$setup = Get-Item -LiteralPath (Join-Path $package 'GeumyiServerCenter-v5.2.1-Setup.exe')
$service = 'Geumyi Server Center Host'
$install = Join-Path $env:ProgramFiles 'Geumyi Server Center'
$data = Join-Path $env:ProgramData 'GeumyiServerCenter'
$clientData = Join-Path $env:APPDATA 'GeumyiServerCenter'
$uninstall = 'HKLM:\Software\Microsoft\Windows\CurrentVersion\Uninstall\GeumyiServerCenter'
$run = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Run'
$approved = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run'
$clientName = 'Geumyi Server Center'
$taskName = 'Geumyi Day10 Velocity wild'
$port = 18794
foreach ($path in $install,$data,$clientData,$uninstall) {
    if (Test-Path -LiteralPath $path) { throw "Existing GSC installation at $path" }
}
foreach ($path in $run,$approved) {
    if ((Test-Path -LiteralPath $path) -and $clientName -in (Get-Item -LiteralPath $path).GetValueNames()) {
        throw 'Existing GSC login registration/approval'
    }
}
if ((Get-Service -Name $service -ErrorAction SilentlyContinue) -or
    (Get-ScheduledTask -TaskPath '\' -TaskName $taskName -ErrorAction SilentlyContinue) -or
    @(Get-NetTCPConnection -State Listen -LocalPort $port,25565,25566 -ErrorAction SilentlyContinue).Count) {
    throw 'Unexpected existing Host, Day10 task or fixture port listener.'
}
$root = [IO.Directory]::CreateDirectory((Join-Path $env:RUNNER_TEMP ('gsc-upgrade-'+[guid]::NewGuid().ToString('N')))).FullName
$hostURL = "http://127.0.0.1:$port"
$token = [guid]::NewGuid().ToString('N')
$config = Join-Path $data 'server.json'
$w = [Text.UTF8Encoding]::new($false)
function Write-JsonFile($path,$object) { [IO.File]::WriteAllText($path,($object | ConvertTo-Json -Depth 12),$w) }
function Assert-ServiceHealth($version) {
    $end = (Get-Date).AddSeconds(45)
    do {
        $health = $null
        try { $health = Invoke-RestMethod "$hostURL/api/health" -TimeoutSec 2 } catch {}
        if ($health.ok -and $health.version -ceq $version -and $health.service -and $health.generation -eq 4) { break }
        Start-Sleep -Milliseconds 400
    } while ((Get-Date) -lt $end)
    if (!$health.ok -or $health.version -cne $version -or !$health.service -or $health.generation -ne 4) { throw "Host $version health missing" }
    $svc = Get-CimInstance Win32_Service -Filter "Name='Geumyi Server Center Host'"
    $listeners = @(Get-NetTCPConnection -State Listen -LocalPort $port)
    if ($svc.State -ne 'Running' -or $svc.StartMode -ne 'Manual' -or $listeners.Count -ne 1 -or
        $listeners[0].LocalAddress -ne '127.0.0.1' -or $listeners[0].OwningProcess -ne $svc.ProcessId) { throw 'Host identity or manual service policy changed' }
    $release = Invoke-RestMethod "$hostURL/api/v5/release" -Headers @{Authorization="Bearer $token"} -TimeoutSec 5
    if ($release.version -cne $version) { throw 'Stored API access changed' }
}
$sc = Join-Path $env:SystemRoot 'System32\sc.exe'
function Get-ServiceAcl {
    $result = @(& $sc sdshow $service)
    if ($LASTEXITCODE -ne 0) { throw 'Reading service ACL failed' }
    return ($result -join '').Trim()
}
$registeredService=$false; $registeredTask=$false; $wizard=$null; $wizardUrl=$null
try {
    foreach ($dir in $install,$data,$clientData) { [void][IO.Directory]::CreateDirectory($dir) }
    $stable = @{
        'GeumyiServerCenter.exe'='65cc29e2ef749976cb9bca59492891f81a6843c29d668017ac9456431e67358d'
        'GeumyiServerHost.exe'='3a8c4674976d4aec12389a922f752c049802904dd45156be6c39f63501d480b7'
        'GMS_OperatingMode_v3.0.1.exe'='71b1d9b076eee34290a75c22dd0c026bee9bc1b1604188a584036ec17f43da82'
    }
    foreach ($file in $stable.Keys) {
        $dst = Join-Path $install $file
        Invoke-WebRequest "https://github.com/geumyi22/Geumyi-Minecraft-System/releases/download/gsc-v5.2.0/$file" -OutFile $dst -UseBasicParsing
        if ((Get-FileHash -LiteralPath $dst).Hash -ne $stable[$file]) { throw "Incorrect original 5.2.0 asset $file" }
    }
    $backends = @()
    foreach ($lane in 'wild','playground') {
        $dir = [IO.Directory]::CreateDirectory((Join-Path $root $lane)).FullName
        $gamePort = if ($lane -eq 'wild') { 25565 } else { 25566 }
        [IO.File]::WriteAllText((Join-Path $dir 'server.properties'),"server-port=$gamePort",$w)
        $backends += @{id=$lane; name=$lane; path=$dir; role='backend'; java_port=$gamePort; start_command='start.bat';
            auto_start=$false; restart_on_crash=$false; update_policy='hold'; update_pin='fixture-original-pin'}
        [IO.File]::WriteAllText((Join-Path $dir 'world-sentinel.txt'),'inert world fixture')
    }
    Write-JsonFile $config @{bind='127.0.0.1'; port=$port; api_token=$token; mobile_enabled=$false; allow_loopback_no_auth=$false;
        pairing_ttl_seconds=471; auto_start_agent=$false; servers=$backends;
        update=@{enabled=$false; repository='offline/fixture'; channel='stable'; timeout_seconds=7}}
    Write-JsonFile (Join-Path $clientData 'client.json') @{host_url=$hostURL;token=$token}
    Write-JsonFile (Join-Path $data 'role.json') @{role=3;version='5.2.0'}
    foreach ($key in $run,$approved) { if (!(Test-Path -LiteralPath $key)) { [void](New-Item -Path $key -Force) } }
    $sentinel='GSC-QA-Ordinary-'+[guid]::NewGuid().ToString('N')
    $foreign='"C:\Windows\System32\notepad.exe"'
    [void](New-ItemProperty -LiteralPath $run -Name $sentinel -Value $foreign -PropertyType String)
    [byte[]]$disabled=3,0,0,0,17,0,0,0,0,0,0,0
    [void](New-ItemProperty -LiteralPath $approved -Name $clientName -Value $disabled -PropertyType Binary)
    $action=New-ScheduledTaskAction -Execute "$env:SystemRoot\System32\cmd.exe" -Argument '/d /c exit 0'
    $trigger=New-ScheduledTaskTrigger -Once -At (Get-Date).AddYears(5)
    Register-ScheduledTask -TaskName $taskName -TaskPath '\' -Action $action -Trigger $trigger -User SYSTEM | Out-Null
    $registeredTask=$true
    $scheduler = New-Object -ComObject Schedule.Service
    $scheduler.Connect()
    $folder=$scheduler.GetFolder('\')
    $task=$folder.GetTask($taskName)
    $taskXml=$task.Xml; $taskAcl=$task.GetSecurityDescriptor(7)
    $bin='"'+(Join-Path $install 'GeumyiServerHost.exe')+'" --service --config "'+$config+'"'
    New-Service -Name $service -BinaryPathName $bin -StartupType Manual | Out-Null
    $registeredService=$true
    # A non-default query-status ACE makes service deletion/re-creation observable.
    $descriptor=[Security.AccessControl.RawSecurityDescriptor]::new((Get-ServiceAcl))
    $ace=[Security.AccessControl.CommonAce]::new([Security.AccessControl.AceFlags]::None,
        [Security.AccessControl.AceQualifier]::AccessAllowed,4,[Security.Principal.SecurityIdentifier]::new('S-1-5-32-573'),$false,$null)
    $descriptor.DiscretionaryAcl.InsertAce($descriptor.DiscretionaryAcl.Count,$ace)
    $dacl=$descriptor.GetSddlForm([Security.AccessControl.AccessControlSections]::Access)
    [void](& $sc sdset $service $dacl)
    if ($LASTEXITCODE -ne 0) { throw 'Creating fixture service ACL failed' }
    Start-Service -Name $service
    Assert-ServiceHealth '5.2.0'
    $serviceAcl=Get-ServiceAcl
    $oldConfigHash=(Get-FileHash -LiteralPath $config).Hash
    Write-Output 'Verified hash-pinned 5.2.0 service, manual start, authenticated API and pre-upgrade startup state.'

    $wizard=Start-Process -FilePath $setup.FullName -WindowStyle Hidden -PassThru
    $end=(Get-Date).AddSeconds(45)
    do {
        $listen=@(Get-NetTCPConnection -State Listen -OwningProcess $wizard.Id -ErrorAction SilentlyContinue)
        if ($listen.Count -eq 1 -and $listen[0].LocalAddress -eq '127.0.0.1') { $wizardUrl='http://127.0.0.1:'+$listen[0].LocalPort; break }
        if ($wizard.HasExited) { throw 'Installer exited before wizard startup' }
        Start-Sleep -Milliseconds 300
    } while ((Get-Date) -lt $end)
    if (!$wizardUrl) { throw 'Installer wizard not listening' }
    $found=Invoke-RestMethod "$wizardUrl/api/discover" -TimeoutSec 20
    if ($found.existing_role -ne 3 -or $found.install_dir -ne $install -or $found.client_run_registered -ne $false) { throw 'Existing role or Run policy not detected in installer' }
    $options=@{role=3;install_dir=$install;wild_path=$backends[0].path;play_path=$backends[1].path;
        autostart_client=$false;preserve_client_startup=$true;remote=$false;dedicated_optimize=$false}
    $accepted=Invoke-RestMethod "$wizardUrl/api/install" -Method Post -ContentType 'application/json' -Body ($options|ConvertTo-Json)
    if (!$accepted.accepted) { throw 'Upgrade not accepted' }
    $end=(Get-Date).AddMinutes(5)
    do {
        Start-Sleep -Milliseconds 750
        $progress=Invoke-RestMethod "$wizardUrl/api/progress" -TimeoutSec 5
        if ($progress.error) { throw ("Installer reported "+$progress.error) }
        if ($progress.done) { break }
    } while ((Get-Date) -lt $end)
    if (!$progress.done) { throw 'Upgrade timed out' }
    Assert-ServiceHealth '5.2.1'
    $clientCfg=Get-Content -LiteralPath (Join-Path $clientData 'client.json') -Raw | ConvertFrom-Json
    $pairingUrls=@([IO.File]::ReadAllLines((Join-Path $data 'PAIRING.txt')) |
        Where-Object { $_ -match '^(HostURL|TailscaleURL)=' } | ForEach-Object { [uri]($_.Split('=',2)[1]) })
    if ($clientCfg.host_url -ne $hostURL -or $pairingUrls.Count -lt 1 -or
        @($pairingUrls | Where-Object Port -ne $port).Count) { throw 'Client or pairing instructions lost the custom Host port' }
    $svc=Get-CimInstance Win32_Service -Filter "Name='Geumyi Server Center Host'"
    if ($svc.PathName -cne $bin -or $svc.StartName -ne 'LocalSystem' -or (Get-ServiceAcl) -cne $serviceAcl) { throw 'Service definition changed' }
    foreach ($file in @('GeumyiServerHost.exe','GeumyiServerCenter.exe','GMS_OperatingMode_v3.0.2.exe')) {
        if ((Get-FileHash (Join-Path $install $file)).Hash -ne (Get-FileHash (Join-Path $package $file)).Hash) { throw "Wrong installed payload $file" }
    }
    if ((Get-FileHash (Join-Path $install 'GMS_OperatingMode_v3.0.1.exe')).Hash -ne $stable['GMS_OperatingMode_v3.0.1.exe']) { throw 'Existing 3.0.1 companion changed' }
    $after=Get-Content -LiteralPath $config -Raw | ConvertFrom-Json
    if ($after.auto_start_agent -ne $false -or $after.allow_loopback_no_auth -ne $false -or $after.servers.Count -ne 2 -or
        $after.pairing_ttl_seconds -ne 471 -or $after.update.enabled -ne $false -or $after.update.repository -ne 'offline/fixture') { throw 'Host settings changed' }
    foreach ($server in $after.servers) {
        if ($server.update_pin -cne 'fixture-original-pin' -or $server.update_policy -cne 'hold' -or $server.role -cne 'backend' -or
            $server.auto_start -ne $false -or $server.restart_on_crash -ne $false -or
            [IO.File]::ReadAllText((Join-Path $server.path 'world-sentinel.txt')) -cne 'inert world fixture') { throw 'Existing backend settings or data changed' }
    }
    $snapshots=@(Get-ChildItem (Join-Path $data 'Backup') -Filter 'server-before-v5.2.1-*.json' |
        Where-Object { (Get-FileHash -LiteralPath $_.FullName).Hash -eq $oldConfigHash })
    if ($snapshots.Count -ne 1) { throw 'Byte-identical configuration backup missing' }
    $k=Get-Item -LiteralPath $run
    if ($clientName -in $k.GetValueNames() -or $k.GetValue($sentinel) -cne $foreign -or
        [Convert]::ToBase64String((Get-Item -LiteralPath $approved).GetValue($clientName)) -cne [Convert]::ToBase64String($disabled)) { throw 'Login-start registrations changed' }
    $task=$folder.GetTask($taskName)
    if ($task.Xml -cne $taskXml -or $task.GetSecurityDescriptor(7) -cne $taskAcl) { throw 'Existing external task changed' }
    $role=Get-Content -LiteralPath (Join-Path $data 'role.json') -Raw | ConvertFrom-Json
    if ($role.version -cne '5.2.1' -or $role.role -ne 3 -or (Get-ItemProperty $uninstall).DisplayVersion -cne '5.2.1') { throw 'Upgrade version metadata incomplete' }
    Write-Output 'GSC_520_TO_521_SETUP_MANUAL_SERVICE_ACL_ABSENT_RUN_APPROVAL_CONFIG_BACKUP_TASK_PASS'
} finally {
    if ($wizardUrl -and !$wizard.HasExited) {
        try { [void](Invoke-RestMethod "$wizardUrl/api/finish" -Method Post -ContentType 'application/json' -Body '{"launch":false}' -TimeoutSec 3) } catch {}
    }
    if ($registeredService) { Stop-Service -Name $service -ErrorAction Continue; & $sc delete $service }
    if ($registeredTask) { Unregister-ScheduledTask -TaskName $taskName -TaskPath '\' -Confirm:$false }
}
