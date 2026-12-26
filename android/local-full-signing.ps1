#requires -Version 7.2
# Local Android Full dev identity. No keystore or password is an output artifact.
# Load this after dev-tools.ps1, exclusively for org.tailnetobserver.full.dev.
function Get-FullSignerDirectory([switch]$Create) {
    if (!$IsWindows) { throw 'Local Full signing requires Windows DPAPI.' }
    $sid = [Security.Principal.WindowsIdentity]::GetCurrent().User
    $local = [Environment]::GetFolderPath([Environment+SpecialFolder]::LocalApplicationData)
    $dir = [IO.DirectoryInfo]::new((Join-Path $local 'TailnetObserver.AndroidFull.DevSigner'))
    if ($Create) {
        if (Test-Path -LiteralPath $dir.FullName) { throw 'Development signer directory already exists. Reuse it without -Create.' }
        $acl = [Security.AccessControl.DirectorySecurity]::new()
        $acl.SetOwner($sid)
        $acl.SetAccessRuleProtection($true, $false)
        $acl.AddAccessRule([Security.AccessControl.FileSystemAccessRule]::new($sid,'FullControl','ContainerInherit, ObjectInherit','None','Allow'))
        [IO.FileSystemAclExtensions]::Create($dir,$acl)
    }
    $dir.Refresh()
    if (!$dir.Exists -or $dir.Attributes -band [IO.FileAttributes]::ReparsePoint) {
        throw 'Expected a private local Full development signer. Initialize it explicitly.'
    }
    $items = @($dir) + @($dir.EnumerateFileSystemInfos())
    foreach ($item in $items) {
        if ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) { throw 'Refusing signer link' }
        if ($item -ne $dir -and ($item -isnot [IO.FileInfo] -or $item.Name -cnotin 'dev.p12','password.dpapi')) {
            throw 'Unexpected local signer entry'
        }
        $sec = Get-Acl -LiteralPath $item.FullName
        $rules = @($sec.GetAccessRules($true,$true,[Security.Principal.SecurityIdentifier]))
        if (($item -eq $dir -and !$sec.AreAccessRulesProtected) -or $sec.GetOwner([Security.Principal.SecurityIdentifier]) -ne $sid -or
            $rules.Count -ne 1 -or $rules[0].IdentityReference -ne $sid -or $rules[0].AccessControlType -ne 'Allow' -or
            $rules[0].FileSystemRights -ne [Security.AccessControl.FileSystemRights]::FullControl) {
            throw 'Unexpected development signer ownership or access'
        }
    }
    if ($items.Count -ne $(if ($Create) {1} else {3})) { throw 'Incomplete development signer' }
    $dir.FullName
}

function Initialize-FullDevelopmentSigner([string]$Jdk) {
    $dir = Get-FullSignerDirectory -Create
    $key = Join-Path $dir 'dev.p12'
    $protected = Join-Path $dir 'password.dpapi'
    $bytes = [Security.Cryptography.RandomNumberGenerator]::GetBytes(32)
    $old = $env:OBSERVER_ANDROID_DEV_PASSWORD
    try {
        $sealed = [Security.Cryptography.ProtectedData]::Protect($bytes,$null,[Security.Cryptography.DataProtectionScope]::CurrentUser)
        $stream = [IO.File]::Open($protected,'CreateNew','Write','None')
        try { $stream.Write($sealed,0,$sealed.Length) } finally { $stream.Dispose() }
        $env:OBSERVER_ANDROID_DEV_PASSWORD = [Convert]::ToHexString($bytes)
        & (Join-Path $Jdk 'bin/keytool.exe') -genkeypair -storetype PKCS12 -keystore $key -alias observer-full-local -keyalg RSA -keysize 3072 -validity 3650 -dname 'CN=Tailnet Observer Full Local Development' -storepass:env OBSERVER_ANDROID_DEV_PASSWORD -keypass:env OBSERVER_ANDROID_DEV_PASSWORD -noprompt
        Assert-AndroidStep 'initialize local signer'
    } finally {
        $env:OBSERVER_ANDROID_DEV_PASSWORD = $old
        [Array]::Clear($bytes,0,$bytes.Length)
    }
    $null = Get-FullSignerDirectory
    'Local Android Full development identity initialized.'
}

function Complete-LocalFullApk($Tools,[string]$Dir,[string]$Name) {
    $dirKey = Get-FullSignerDirectory
    $key = Join-Path $dirKey 'dev.p12'
    $apk = Join-Path $Dir $Name
    $aligned = Join-Path $Dir 'aligned.apk'
    if ((Test-Path -LiteralPath $apk) -or (Test-Path -LiteralPath $aligned)) { throw 'Refusing to replace APK' }
    & $Tools.Align -P 16 4 (Join-Path $Dir 'unsigned.apk') $aligned
    Assert-AndroidStep 'alignment'
    $info = @(& $Tools.Aapt dump badging $aligned)
    Assert-AndroidStep 'preview ID'
    if (!($info -cmatch "^package: name='org[.]tailnetobserver[.]full[.]dev' versionCode='[0-9]+' versionName='[A-Za-z0-9.+-]+-dev' ")) {
        throw 'This identity only signs Android Full local development builds'
    }
    $sealed = [IO.File]::ReadAllBytes((Join-Path $dirKey 'password.dpapi'))
    $bytes = [Security.Cryptography.ProtectedData]::Unprotect($sealed,$null,[Security.Cryptography.DataProtectionScope]::CurrentUser)
    $old = $env:OBSERVER_ANDROID_DEV_PASSWORD
    try {
        $env:OBSERVER_ANDROID_DEV_PASSWORD = [Convert]::ToHexString($bytes)
        & $Tools.Java -jar $Tools.Sign sign --ks $key --ks-key-alias observer-full-local --ks-pass env:OBSERVER_ANDROID_DEV_PASSWORD --min-sdk-version 26 --v4-signing-enabled false --out $apk $aligned
        Assert-AndroidStep 'local Full development signature'
    } finally {
        $env:OBSERVER_ANDROID_DEV_PASSWORD = $old
        [Array]::Clear($bytes,0,$bytes.Length)
    }
    & $Tools.Java -jar $Tools.Sign verify --verbose --print-certs $apk
    Assert-AndroidStep 'local Full signature check'
    & $Tools.Align -c -P 16 4 $apk
    Assert-AndroidStep 'final alignment'
}
