; kbx installer for Windows, built by scripts/package-windows.sh.
; Installs for the current user under %LOCALAPPDATA%\Programs\kbx: no
; administrator rights, and the folder stays writable for in-app updates.
;
; Defines (makensis -D...): VERSION, VIVERSION (a.b.c.d), ARCH (amd64|arm64),
; SRC (folder with kbx.exe, kbx-mcp.exe and agent\), OUTFILE, and optionally ICON.

Unicode true
!include "MUI2.nsh"
!include "FileFunc.nsh"
!include "LogicLib.nsh"
!include "x64.nsh"

!define UNINST_KEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\kbx"

Name "KBX"
OutFile "${OUTFILE}"
RequestExecutionLevel user
InstallDir "$LOCALAPPDATA\Programs\kbx"
InstallDirRegKey HKCU "${UNINST_KEY}" "InstallLocation"
SetCompressor /SOLID lzma
!ifdef ICON
  !define MUI_ICON "${ICON}"
  !define MUI_UNICON "${ICON}"
!endif

VIProductVersion "${VIVERSION}"
VIAddVersionKey "ProductName" "KBX"
VIAddVersionKey "ProductVersion" "${VERSION}"
VIAddVersionKey "FileVersion" "${VERSION}"
VIAddVersionKey "FileDescription" "KBX installer"
VIAddVersionKey "LegalCopyright" "kbx authors"

!define MUI_FINISHPAGE_RUN "$INSTDIR\kbx.exe"
!insertmacro MUI_PAGE_DIRECTORY
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE "English"
!insertmacro MUI_LANGUAGE "SimpChinese"

LangString WrongArch ${LANG_ENGLISH} "This installer is for Windows on ARM. Download the amd64 installer for this computer."
LangString WrongArch ${LANG_SIMPCHINESE} "这个安装包只适用于 ARM 版 Windows，请下载 amd64 版安装包。"

LangString Running ${LANG_ENGLISH} "KBX is running. Quit it from its icon in the notification area, then click Retry."
LangString Running ${LANG_SIMPCHINESE} "KBX 正在运行。请从通知区域的 KBX 图标退出，然后点击“重试”。"

; Closing the kbx window only hides it, so kbx may well be running. Windows
; refuses to open the file of a running program for writing.
!macro WaitForExit
  ${If} ${FileExists} "$INSTDIR\kbx.exe"
    ${Do}
      ClearErrors
      FileOpen $0 "$INSTDIR\kbx.exe" a
      ${IfNot} ${Errors}
        FileClose $0
        ${ExitDo}
      ${EndIf}
      MessageBox MB_RETRYCANCEL|MB_ICONEXCLAMATION "$(Running)" /SD IDCANCEL IDRETRY +2
      Abort
    ${Loop}
  ${EndIf}
!macroend

Function .onInit
  !if "${ARCH}" == "arm64"
    ${IfNot} ${IsNativeARM64}
      MessageBox MB_ICONSTOP "$(WrongArch)"
      Abort
    ${EndIf}
  !endif
FunctionEnd

Section "KBX"
  !insertmacro WaitForExit
  SetOutPath "$INSTDIR"
  ; agent packages carry the version in their names: drop the old ones
  ; (only kbx's own files, in case the chosen folder already had an agent folder)
  Delete "$INSTDIR\agent\kbx-agent-*.gz"
  File "${SRC}\kbx.exe"
  File "${SRC}\kbx-mcp.exe"
  SetOutPath "$INSTDIR\agent"
  File "${SRC}\agent\*.gz"
  SetOutPath "$INSTDIR"

  WriteUninstaller "$INSTDIR\uninstall.exe"
  ; Windows ignores case: overwriting an older kbx.lnk would keep its name
  Delete "$SMPROGRAMS\KBX.lnk"
  CreateShortcut "$SMPROGRAMS\KBX.lnk" "$INSTDIR\kbx.exe"

  WriteRegStr HKCU "${UNINST_KEY}" "DisplayName" "KBX"
  WriteRegStr HKCU "${UNINST_KEY}" "DisplayVersion" "${VERSION}"
  WriteRegStr HKCU "${UNINST_KEY}" "Publisher" "kbx"
  WriteRegStr HKCU "${UNINST_KEY}" "DisplayIcon" "$INSTDIR\kbx.exe"
  WriteRegStr HKCU "${UNINST_KEY}" "InstallLocation" "$INSTDIR"
  WriteRegStr HKCU "${UNINST_KEY}" "UninstallString" '"$INSTDIR\uninstall.exe"'
  WriteRegStr HKCU "${UNINST_KEY}" "QuietUninstallString" '"$INSTDIR\uninstall.exe" /S'
  WriteRegDWORD HKCU "${UNINST_KEY}" "NoModify" 1
  WriteRegDWORD HKCU "${UNINST_KEY}" "NoRepair" 1
  ${GetSize} "$INSTDIR" "/S=0K" $0 $1 $2
  WriteRegDWORD HKCU "${UNINST_KEY}" "EstimatedSize" "$0"
SectionEnd

; Settings and connections live in kbx's data folder, not here: uninstalling
; keeps them, like the kbx-mcp copy installed under ~/.kbx.
Section "Uninstall"
  !insertmacro WaitForExit
  Delete "$INSTDIR\kbx.exe"
  Delete "$INSTDIR\kbx-mcp.exe"
  Delete "$INSTDIR\uninstall.exe"
  Delete "$INSTDIR\agent\kbx-agent-*.gz"
  RMDir "$INSTDIR\agent"
  RMDir "$INSTDIR"
  Delete "$SMPROGRAMS\KBX.lnk"
  DeleteRegKey HKCU "${UNINST_KEY}"
SectionEnd
