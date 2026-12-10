param(
    [Parameter(Mandatory)][ValidatePattern('^[a-f0-9]{8}$')][string]$TestIdentity,
    [Parameter(Mandatory)][version]$CurrentVersion,
    [Parameter(Mandatory)][version]$LatestVersion,
    [switch]$RequirePending,
    [switch]$RemainPaused,
    [switch]$PreviouslyEnabled
)

$ErrorActionPreference = 'Stop'
if ($RequirePending -and $RemainPaused) { throw 'Choose either the pending request or paused host scenario.' }
Add-Type -AssemblyName UIAutomationClient,UIAutomationTypes
$product = "Romate Installer Test $TestIdentity"
$target = Join-Path $env:LOCALAPPDATA "Programs/$product/Romate.exe"
$settings = Join-Path $env:LOCALAPPDATA "$product/updates"

function Get-TestRegistration {
    $keys = @('HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\*','HKLM:\Software\Microsoft\Windows\CurrentVersion\Uninstall\*')
    Get-ItemProperty -Path $keys -ErrorAction SilentlyContinue | Where-Object DisplayName -eq $product
}

function Wait-Until([scriptblock]$Probe, [string]$Description, [int]$Seconds = 15) {
    $deadline = [DateTime]::UtcNow.AddSeconds($Seconds)
    do {
        $value = & $Probe
        if ($value) { return $value }
        Start-Sleep -Milliseconds 250
    } while ([DateTime]::UtcNow -lt $deadline)
    throw "Timed out waiting for $Description."
}

function Find-Control([int]$ProcessId, [string]$Value, [switch]$ById) {
    $property = if ($ById) { [Windows.Automation.AutomationElement]::AutomationIdProperty }
        else { [Windows.Automation.AutomationElement]::NameProperty }
    $name = [Windows.Automation.PropertyCondition]::new($property, $Value)
    $process = [Windows.Automation.PropertyCondition]::new(
        [Windows.Automation.AutomationElement]::ProcessIdProperty, $ProcessId)
    $windows = [Windows.Automation.AutomationElement]::RootElement.FindAll(
        [Windows.Automation.TreeScope]::Children, $process)
    for ($index = 0; $index -lt $windows.Count; $index++) {
        try {
            $control = $windows.Item($index).FindFirst([Windows.Automation.TreeScope]::Descendants, $name)
            if ($control) { return $control }
        } catch [Windows.Automation.ElementNotAvailableException] { }
    }
}

function Invoke-Control($Control) {
    $Control.GetCurrentPattern([Windows.Automation.InvokePattern]::Pattern).Invoke()
}

$old = Wait-Until { Get-Process -Name Romate -ErrorAction SilentlyContinue | Where-Object Path -eq $target } 'isolated Romate'
if ((Get-TestRegistration).DisplayVersion -ne $CurrentVersion.ToString(3)) {
    throw 'Unexpected initial isolated installation version.'
}
$state = if ($RequirePending) { '待确认' } else { '在线' }
Wait-Until { Find-Control $old.Id $state } "host state $state" | Out-Null
if ($RemainPaused) {
    Invoke-Control (Wait-Until { Find-Control $old.Id 'OpenSettings' -ById } 'settings button')
    Invoke-Control (Wait-Until { Find-Control $old.Id '暂停接收连接' } 'pause accepting connections')
    Wait-Until { Find-Control $old.Id '离线' } 'paused host' | Out-Null
}
Invoke-Control (Wait-Until { Find-Control $old.Id 'OpenSettings' -ById } 'settings button')
Invoke-Control (Wait-Until {
    $menu = Find-Control $old.Id '版本与更新 · 有更新'
    if (!$menu) { $menu = Find-Control $old.Id '版本与更新' }
    $menu
} 'update menu entry')
$toggle = Wait-Until { Find-Control $old.Id '空闲时自动安装更新' } 'automatic update checkbox'
$togglePattern = $toggle.GetCurrentPattern([Windows.Automation.TogglePattern]::Pattern)
if ($PreviouslyEnabled) {
    if ($togglePattern.Current.ToggleState -ne [Windows.Automation.ToggleState]::On) {
        throw 'Automatic installation preference did not survive a restart.'
    }
    Invoke-Control (Wait-Until { Find-Control $old.Id '检查更新' } 'check update button')
    $expected = "当前版本  " + $CurrentVersion.ToString(3) + [char]10 + "最新版本  " + $LatestVersion.ToString(3)
    Wait-Until { Find-Control $old.Id $expected } 'newest release in the dialog' | Out-Null
} else {
    if ($togglePattern.Current.ToggleState -ne [Windows.Automation.ToggleState]::Off) {
        throw 'Automatic installation was already enabled in the isolated profile.'
    }
    $togglePattern.Toggle()
    Wait-Until { Test-Path -LiteralPath (Join-Path $settings 'automatic') } 'automatic update preference' | Out-Null
}
Invoke-Control (Wait-Until { Find-Control $old.Id '关闭' } 'update dialog close button')
if ($RequirePending) {
    Start-Sleep -Seconds 2
    if ((Get-TestRegistration).DisplayVersion -ne $CurrentVersion.ToString(3) -or !(Find-Control $old.Id '待确认')) {
        throw 'Automatic update interrupted a live approval request.'
    }
    Invoke-Control (Wait-Until { Find-Control $old.Id 'Decline' -ById } 'decline test request')
    'Pending approval survived the automatic update request.'
}
$new = Wait-Until {
    if ((Get-TestRegistration).DisplayVersion -eq $LatestVersion.ToString(3)) {
        Get-Process -Name Romate -ErrorAction SilentlyContinue | Where-Object { $_.Path -eq $target -and $_.Id -ne $old.Id }
    }
} 'MSI upgrade and restarted isolated app' 65
$expectedState = if ($RemainPaused) { '离线' } else { '在线' }
Wait-Until {
    $label = Find-Control $new.Id 'StateLabel' -ById
    if ($label.Current.Name -eq $expectedState) { $true }
} "host state $expectedState after restart" | Out-Null
if ($RemainPaused) {
    Start-Sleep -Seconds 2
    if ((Find-Control $new.Id 'StateLabel' -ById).Current.Name -ne $expectedState) { throw 'The paused host later went online.' }
}
$result = @(Get-Content -LiteralPath (Join-Path $settings 'result.txt'))
if ($result.Count -ne 2 -or $result[0] -ne $LatestVersion.ToString(3) -or $result[1] -ne '0') {
    throw 'The installer did not record a successful upgrade.'
}
"Verified the per-user automatic upgrade to $($LatestVersion.ToString(3)), relaunch and preserved host state ($expectedState)."
