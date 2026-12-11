param([Parameter(Mandatory)][string]$EventLog)
$ErrorActionPreference = 'Stop'

Add-Type -AssemblyName System.Windows.Forms
Add-Type -AssemblyName System.Drawing

$form = New-Object Windows.Forms.Form
$form.Text = 'Romate isolated input test'
$form.StartPosition = 'Manual'
$form.ClientSize = New-Object Drawing.Size(620, 240)
$form.TopMost = $true
$box = New-Object Windows.Forms.TextBox
$box.AccessibleName = 'Romate test text'
$box.ImeMode = [Windows.Forms.ImeMode]::Disable
$box.Multiline = $true
$box.Dock = 'Fill'
$form.Controls.Add($box)

function Record([string]$Event) {
    [IO.File]::AppendAllText($EventLog, $Event + "`n")
}

$form.add_Shown({
    $screen = [Windows.Forms.Screen]::PrimaryScreen.Bounds
    $form.Location = [Drawing.Point]::new($screen.Left + 24, $screen.Top + 32)
    $form.Activate()
    Record ('window ' + $form.Handle.ToInt64())
})
$box.add_MouseDown({
    param($sender, $event)
    if ($event.Button -eq [Windows.Forms.MouseButtons]::Left) { Record 'left-down' }
    if ($event.Button -eq [Windows.Forms.MouseButtons]::Right) { Record 'right-down' }
})
$box.add_MouseUp({
    param($sender, $event)
    if ($event.Button -eq [Windows.Forms.MouseButtons]::Left) { Record 'left-up' }
    if ($event.Button -eq [Windows.Forms.MouseButtons]::Right) { Record 'right-up' }
})
$box.add_TextChanged({
    if ($box.Text -eq 'romate-smoke') { Record 'expected-text' }
})

[Windows.Forms.Application]::Run($form)
