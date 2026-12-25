; Theseus installer for Windows, built by scripts/package-windows.sh.
; Installs for the current user under %LOCALAPPDATA%\Programs\theseus: no
; administrator rights, and the folder stays writable for in-app updates. Only
; removing the background service of the cluster network, which Theseus installs
; when the user asks for it, takes an administrator.
;
; Defines (makensis -D...): VERSION, VIVERSION (a.b.c.d), ARCH (amd64|arm64),
; SRC (folder with theseus.exe, theseus-mcp.exe, theseus-tun.exe and wintun.dll), OUTFILE, and optionally ICON.

Unicode true
!include "MUI2.nsh"
!include "FileFunc.nsh"
!include "LogicLib.nsh"
!include "x64.nsh"

!define UNINST_KEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\theseus"

Name "Theseus"
OutFile "${OUTFILE}"
RequestExecutionLevel user
InstallDir "$LOCALAPPDATA\Programs\theseus"
InstallDirRegKey HKCU "${UNINST_KEY}" "InstallLocation"
SetCompressor /SOLID lzma
!ifdef ICON
  !define MUI_ICON "${ICON}"
  !define MUI_UNICON "${ICON}"
!endif

VIProductVersion "${VIVERSION}"
VIAddVersionKey "ProductName" "Theseus"
VIAddVersionKey "ProductVersion" "${VERSION}"
VIAddVersionKey "FileVersion" "${VERSION}"
VIAddVersionKey "FileDescription" "Theseus installer"
VIAddVersionKey "LegalCopyright" "Theseus authors"

!define MUI_FINISHPAGE_RUN "$INSTDIR\theseus.exe"
!insertmacro MUI_PAGE_DIRECTORY
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE "English"
!insertmacro MUI_LANGUAGE "SimpChinese"

LangString WrongArch ${LANG_ENGLISH} "This installer is for Windows on ARM. Download the amd64 installer for this computer."
LangString WrongArch ${LANG_SIMPCHINESE} "这个安装包只适用于 ARM 版 Windows，请下载 amd64 版安装包。"

LangString Running ${LANG_ENGLISH} "Theseus is running. Quit it from its icon in the notification area, then click Retry."
LangString Running ${LANG_SIMPCHINESE} "Theseus 正在运行。请从通知区域的 Theseus 图标退出，然后点击“重试”。"

; Closing the Theseus window only hides it, so Theseus may well be running. Windows
; refuses to open the file of a running program for writing.
!macro WaitForExit
  ${If} ${FileExists} "$INSTDIR\theseus.exe"
    ${Do}
      ClearErrors
      FileOpen $0 "$INSTDIR\theseus.exe" a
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

Section "Theseus"
  !insertmacro WaitForExit
  SetOutPath "$INSTDIR"
  File "${SRC}\theseus.exe"
  File "${SRC}\theseus-mcp.exe"
  File "${SRC}\theseus-tun.exe"
  File "${SRC}\wintun.dll"

  WriteUninstaller "$INSTDIR\uninstall.exe"
  ; Windows ignores case: overwriting an older theseus.lnk would keep its name
  Delete "$SMPROGRAMS\Theseus.lnk"
  CreateShortcut "$SMPROGRAMS\Theseus.lnk" "$INSTDIR\theseus.exe"

  WriteRegStr HKCU "${UNINST_KEY}" "DisplayName" "Theseus"
  WriteRegStr HKCU "${UNINST_KEY}" "DisplayVersion" "${VERSION}"
  WriteRegStr HKCU "${UNINST_KEY}" "Publisher" "theseus"
  WriteRegStr HKCU "${UNINST_KEY}" "DisplayIcon" "$INSTDIR\theseus.exe"
  WriteRegStr HKCU "${UNINST_KEY}" "InstallLocation" "$INSTDIR"
  WriteRegStr HKCU "${UNINST_KEY}" "UninstallString" '"$INSTDIR\uninstall.exe"'
  WriteRegStr HKCU "${UNINST_KEY}" "QuietUninstallString" '"$INSTDIR\uninstall.exe" /S'
  WriteRegDWORD HKCU "${UNINST_KEY}" "NoModify" 1
  WriteRegDWORD HKCU "${UNINST_KEY}" "NoRepair" 1
  ${GetSize} "$INSTDIR" "/S=0K" $0 $1 $2
  WriteRegDWORD HKCU "${UNINST_KEY}" "EstimatedSize" "$0"
SectionEnd

; Settings and connections live in Theseus's data folder, not here: uninstalling
; keeps them, like the theseus-mcp copy installed under ~/.theseus.
Section "Uninstall"
  !insertmacro WaitForExit
  ReadRegStr $0 HKLM "SYSTEM\CurrentControlSet\Services\theseus-tun" "ImagePath"
  ${If} $0 != ""
    ExecShellWait "runas" "$INSTDIR\theseus-tun.exe" "uninstall" SW_HIDE
  ${EndIf}
  Delete "$INSTDIR\theseus.exe"
  Delete "$INSTDIR\theseus.exe.old.*" ; what an in-app update could not delete while Theseus ran
  Delete "$INSTDIR\.*.update-*" ; downloads that Theseus did not live to finish
  Delete "$INSTDIR\theseus-mcp.exe"
  Delete "$INSTDIR\theseus-tun.exe"
  Delete "$INSTDIR\wintun.dll"
  Delete "$INSTDIR\uninstall.exe"
  RMDir "$INSTDIR"
  Delete "$SMPROGRAMS\Theseus.lnk"
  DeleteRegKey HKCU "${UNINST_KEY}"
SectionEnd
