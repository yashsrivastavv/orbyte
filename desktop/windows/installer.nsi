; Orbyte-Setup.exe: installs Orbyte for you alone (no administrator), adds it
; to the Start menu and to Settings › Apps. Built by scripts/package-windows.sh.
Unicode true
!include MUI2.nsh
!include FileFunc.nsh
Name "Orbyte"
OutFile "${OUT}"
InstallDir "$LOCALAPPDATA\Programs\Orbyte"
RequestExecutionLevel user
SetCompressor /SOLID lzma
VIProductVersion "${VI}"
VIAddVersionKey "ProductName" "Orbyte"
VIAddVersionKey "FileDescription" "Orbyte Setup"
VIAddVersionKey "FileVersion" "${VERSION}"
VIAddVersionKey "LegalCopyright" "Yash Srivastava"
!define MUI_ICON "${ICON}"
!define MUI_UNICON "${ICON}"
!define KEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\Orbyte"
!insertmacro MUI_PAGE_INSTFILES
!define MUI_FINISHPAGE_RUN "$INSTDIR\Orbyte.exe"
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE "English"

; Close a running Orbyte: ask it to quit (the agents' WSL keeps running a
; little on its own, long enough for an update), then wait for it.
!macro CloseOrbyte
  FindWindow $0 "OrbyteTray"
  ${If} $0 <> 0
    SendMessage $0 0x8004 0 0 /TIMEOUT=5000
    Sleep 1000
  ${EndIf}
!macroend

Section
  !insertmacro CloseOrbyte
  SetOutPath "$INSTDIR"
  File "/oname=Orbyte.exe" "${EXE}"
  WriteUninstaller "$INSTDIR\Uninstall.exe"
  CreateShortcut "$SMPROGRAMS\Orbyte.lnk" "$INSTDIR\Orbyte.exe"
  WriteRegStr HKCU "${KEY}" "DisplayName" "Orbyte"
  WriteRegStr HKCU "${KEY}" "DisplayVersion" "${VERSION}"
  WriteRegStr HKCU "${KEY}" "Publisher" "Yash Srivastava"
  WriteRegStr HKCU "${KEY}" "DisplayIcon" "$INSTDIR\Orbyte.exe"
  WriteRegStr HKCU "${KEY}" "URLInfoAbout" "https://getorbyte.dev"
  WriteRegStr HKCU "${KEY}" "UninstallString" '"$INSTDIR\Uninstall.exe"'
  WriteRegStr HKCU "${KEY}" "QuietUninstallString" '"$INSTDIR\Uninstall.exe" /S'
  WriteRegDWORD HKCU "${KEY}" "NoModify" 1
  WriteRegDWORD HKCU "${KEY}" "NoRepair" 1
SectionEnd

; Leaves the daemon and your agents' work in WSL alone.
Section "Uninstall"
  !insertmacro CloseOrbyte
  Delete "$INSTDIR\Orbyte.exe"
  Delete "$INSTDIR\Uninstall.exe"
  RMDir "$INSTDIR"
  Delete "$SMPROGRAMS\Orbyte.lnk"
  DeleteRegValue HKCU "Software\Microsoft\Windows\CurrentVersion\Run" "Orbyte"
  DeleteRegKey HKCU "${KEY}"
SectionEnd
