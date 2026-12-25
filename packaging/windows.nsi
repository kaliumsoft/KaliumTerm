Unicode true
Name "KaliumTerm"
OutFile "..\dist\kaliumterm-windows-amd64-setup.exe"
!define UNINSTALL_KEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\KaliumTerm"
!define OLD_UNINSTALL_KEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\KyroTerm"
InstallDir "$LOCALAPPDATA\Programs\KaliumTerm"
InstallDirRegKey HKCU "${UNINSTALL_KEY}" "InstallLocation"
RequestExecutionLevel user

LicenseText "Review the KaliumTerm AGPLv3 license and the bundled Ghostty MIT license."
LicenseData "..\package-input\Installer-LICENSE.txt"
LicenseForceSelection checkbox "I accept the license terms"
Page license
Page directory
Page instfiles
UninstPage uninstConfirm
UninstPage instfiles

Section "Install"
    ; Remove KyroTerm, the former name, before installing: $INSTDIR may be its folder.
    ReadRegStr $0 HKCU "${OLD_UNINSTALL_KEY}" "InstallLocation"
    StrCmp $0 "" old_done
    Delete "$0\kyroterm.exe"
    ; Still there: it is running, so leave that installation whole.
    IfFileExists "$0\kyroterm.exe" old_done
    Delete "$0\ghostty-vt.dll"
    Delete "$0\KyroTerm-LICENSE.txt"
    Delete "$0\Ghostty-LICENSE.txt"
    Delete "$0\Uninstall.exe"
    RMDir "$0"
    Delete "$SMPROGRAMS\KyroTerm.lnk"
    DeleteRegKey HKCU "${OLD_UNINSTALL_KEY}"
    old_done:
    SetOutPath "$INSTDIR"
    File /oname=kaliumterm.exe "..\dist\kaliumterm-windows-amd64.exe"
    File "..\package-input\ghostty-vt.dll"
    File "..\package-input\KaliumTerm-LICENSE.txt"
    File "..\package-input\Ghostty-LICENSE.txt"
    WriteUninstaller "$INSTDIR\Uninstall.exe"
    CreateShortcut "$SMPROGRAMS\KaliumTerm.lnk" "$INSTDIR\kaliumterm.exe"
    WriteRegStr HKCU "${UNINSTALL_KEY}" "DisplayName" "KaliumTerm"
    WriteRegStr HKCU "${UNINSTALL_KEY}" "InstallLocation" "$INSTDIR"
    WriteRegStr HKCU "${UNINSTALL_KEY}" "UninstallString" '"$INSTDIR\Uninstall.exe"'
    WriteRegDWORD HKCU "${UNINSTALL_KEY}" "NoModify" 1
    WriteRegDWORD HKCU "${UNINSTALL_KEY}" "NoRepair" 1
SectionEnd

Section "Uninstall"
    Delete "$SMPROGRAMS\KaliumTerm.lnk"
    Delete "$INSTDIR\kaliumterm.exe"
    Delete "$INSTDIR\ghostty-vt.dll"
    Delete "$INSTDIR\KaliumTerm-LICENSE.txt"
    Delete "$INSTDIR\Ghostty-LICENSE.txt"
    Delete "$INSTDIR\Uninstall.exe"
    RMDir "$INSTDIR"
    DeleteRegKey HKCU "${UNINSTALL_KEY}"
SectionEnd
