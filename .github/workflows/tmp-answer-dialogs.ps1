Add-Type -Namespace Win -Name User32 -MemberDefinition @"
[DllImport("user32.dll", CharSet=CharSet.Unicode)] public static extern IntPtr FindWindow(string c, string t);
[DllImport("user32.dll")] public static extern bool PostMessage(IntPtr h, uint m, IntPtr w, IntPtr l);
"@
$end = (Get-Date).AddMinutes(5)
while ((Get-Date) -lt $end) {
  foreach ($title in "Security Warning", "Root Certificate Store") {
    $window = [Win.User32]::FindWindow("#32770", $title)
    if ($window -ne [IntPtr]::Zero) {
      Add-Content dialogs.log "answered $title"
      [Win.User32]::PostMessage($window, 0x111, [IntPtr]6, [IntPtr]::Zero) | Out-Null
    }
  }
  Start-Sleep -Milliseconds 500
}
