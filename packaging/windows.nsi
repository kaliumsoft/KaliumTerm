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

; Jumps to "running" when this user runs EXE. If the check itself cannot run,
; setup continues. CSV output does not cut long names short.
!macro CheckProcess EXE APP
    nsExec::Exec /TIMEOUT=10000 '"$SYSDIR\cmd.exe" /D /S /C ""$SYSDIR\tasklist.exe" /FI "USERNAME eq %USERNAME%" /FI "IMAGENAME eq ${EXE}" /FO CSV /NH | "$SYSDIR\find.exe" /I "${EXE}""'
    Pop $0
    StrCpy $1 "${APP}"
    StrCmp $0 "0" running
!macroend

; The app must be closed: its files are in use, and its saved data moves on the
; next start. It is never ended here, as it may have open sessions.
Function CheckRunning
    check:
    !insertmacro CheckProcess "kaliumterm.exe" "KaliumTerm"
    !insertmacro CheckProcess "kaliumterm-windows-amd64.exe" "KaliumTerm"
    !insertmacro CheckProcess "kyroterm.exe" "KyroTerm"
    !insertmacro CheckProcess "kyroterm-windows-amd64.exe" "KyroTerm"
    Return
    running:
    MessageBox MB_RETRYCANCEL|MB_ICONEXCLAMATION "$1 is running. Close it, then choose Retry to continue." /SD IDCANCEL IDRETRY check
    SetErrorLevel 2
    Quit
FunctionEnd

Function .onInit
    Call CheckRunning
FunctionEnd

Section "Install"
    Call CheckRunning ; it may have been started since .onInit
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
