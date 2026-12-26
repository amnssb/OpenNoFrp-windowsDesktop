; OpenNoFrp Desktop - Windows NSIS Installer Script (MUI2)
; Supports:
;   - Simplified Chinese & English UI
;   - Custom install directory (non-C drive supported, default $PROGRAMFILES64\OpenNoFrp Desktop)
;   - Custom data directory (non-C drive supported, default %ProgramData%\OpenNoFrp\client)
;   - Microsoft Edge WebView2 Evergreen Runtime check & bootstrapper prompt
;   - Optional post-install registration & start of OpenNoFrpClient Windows SCM service
;   - Clean whitelist uninstaller with optional preservation of config & credentials

Unicode True
ManifestDPIAware true
SetCompressor /SOLID lzma
RequestExecutionLevel admin

!include "MUI2.nsh"
!include "x64.nsh"
!include "LogicLib.nsh"
!include "nsDialogs.nsh"
!include "FileFunc.nsh"

; -----------------------------------------------------------------------------
; Build-time configurable defines (override with makensis /DNAME=VALUE)
; -----------------------------------------------------------------------------
!ifndef PRODUCT_NAME
  !define PRODUCT_NAME "OpenNoFrp Desktop"
!endif
!ifndef PRODUCT_PUBLISHER
  !define PRODUCT_PUBLISHER "OpenNoFrp Community"
!endif
!ifndef PRODUCT_WEB_SITE
  !define PRODUCT_WEB_SITE "https://github.com/amnssb/OpenNoFrp-windowsDesktop"
!endif
!ifndef PRODUCT_VERSION
  !define PRODUCT_VERSION "0.1.4"
!endif
!ifndef PRODUCT_VERSION_4
  !define PRODUCT_VERSION_4 "0.1.4.0"
!endif
!ifndef BUILD_ARCH
  !define BUILD_ARCH "amd64"
!endif
!ifndef APP_EXE_NAME
  !define APP_EXE_NAME "opennofrp-desktop.exe"
!endif
!ifndef SERVICE_NAME
  !define SERVICE_NAME "OpenNoFrpClient"
!endif
!ifndef APP_BINARY
  !define APP_BINARY "..\..\..\dist\opennofrp-desktop-windows-${BUILD_ARCH}.exe"
!endif
!ifndef WINTUN_LICENSE
  !define WINTUN_LICENSE "..\..\..\internal\core\wintunutil\assets\WINTUN-LICENSE.txt"
!endif
!ifndef APP_ICON
  !define APP_ICON "..\icon.ico"
!endif
!ifndef OUT_FILE
  !define OUT_FILE "..\..\..\dist\OpenNoFrp-windowsDesktop-${PRODUCT_VERSION}-windows-${BUILD_ARCH}-setup.exe"
!endif

!define REG_APP_KEY "Software\OpenNoFrp\Desktop"
!define REG_UNINSTALL_KEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\OpenNoFrpDesktop"
!define WEBVIEW2_CLIENT_GUID "{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}"
!define WEBVIEW2_BOOTSTRAPPER_URL "https://go.microsoft.com/fwlink/p/?LinkId=2124703"
!define WEBVIEW2_DOWNLOAD_PAGE "https://developer.microsoft.com/en-us/microsoft-edge/webview2/"

; -----------------------------------------------------------------------------
; Installer metadata & paths
; -----------------------------------------------------------------------------
Name "${PRODUCT_NAME} ${PRODUCT_VERSION}"
OutFile "${OUT_FILE}"
InstallDir "$PROGRAMFILES64\OpenNoFrp Desktop"
InstallDirRegKey HKLM "${REG_APP_KEY}" "InstallDir"
BrandingText "${PRODUCT_NAME} v${PRODUCT_VERSION} (${BUILD_ARCH})"
ShowInstDetails show
ShowUnInstDetails show

; -----------------------------------------------------------------------------
; MUI2 visual & language settings
; -----------------------------------------------------------------------------
!define MUI_ABORTWARNING
!define MUI_ICON "${APP_ICON}"
!define MUI_UNICON "${APP_ICON}"

!define MUI_LANGDLL_REGISTRY_ROOT "HKLM"
!define MUI_LANGDLL_REGISTRY_KEY "${REG_APP_KEY}"
!define MUI_LANGDLL_REGISTRY_VALUENAME "InstallerLanguage"

; Finish page checkboxes (MUI_FINISHPAGE_RUN executes before MUI_FINISHPAGE_SHOWREADME):
; 1. Register & start OpenNoFrpClient Windows SCM service (runs first so pipe is ready)
; 2. Launch OpenNoFrp Desktop (de-elevated via explorer.exe)
!define MUI_FINISHPAGE_RUN
!define MUI_FINISHPAGE_RUN_TEXT "$(STR_FINISH_REGISTER_SERVICE)"
!define MUI_FINISHPAGE_RUN_FUNCTION "InstallAndStartService"

!define MUI_FINISHPAGE_SHOWREADME
!define MUI_FINISHPAGE_SHOWREADME_TEXT "$(STR_FINISH_LAUNCH)"
!define MUI_FINISHPAGE_SHOWREADME_FUNCTION "LaunchAppDeElevated"

; -----------------------------------------------------------------------------
; Variables
; -----------------------------------------------------------------------------
Var DataDir
Var DataDirDialog
Var DataDirLabel
Var DataDirHintLabel
Var DataDirText
Var DataDirBrowseBtn
Var WasServiceRunning
Var WebView2Installed

; -----------------------------------------------------------------------------
; Installer & Uninstaller Pages (must precede MUI_LANGUAGE macros)
; -----------------------------------------------------------------------------
!insertmacro MUI_PAGE_WELCOME
!insertmacro MUI_PAGE_DIRECTORY
Page custom DataDirPageCreate DataDirPageLeave
!insertmacro MUI_PAGE_COMPONENTS
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH

!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_UNPAGE_FINISH

; -----------------------------------------------------------------------------
; Languages (Simplified Chinese & English)
; -----------------------------------------------------------------------------
!insertmacro MUI_LANGUAGE "SimpChinese"
!insertmacro MUI_LANGUAGE "English"
!insertmacro MUI_RESERVEFILE_LANGDLL

; -----------------------------------------------------------------------------
; PE Version Information for the Setup executable
; -----------------------------------------------------------------------------
VIProductVersion "${PRODUCT_VERSION_4}"
VIAddVersionKey /LANG=${LANG_ENGLISH} "ProductName" "${PRODUCT_NAME}"
VIAddVersionKey /LANG=${LANG_ENGLISH} "CompanyName" "${PRODUCT_PUBLISHER}"
VIAddVersionKey /LANG=${LANG_ENGLISH} "FileDescription" "${PRODUCT_NAME} Setup (${BUILD_ARCH})"
VIAddVersionKey /LANG=${LANG_ENGLISH} "FileVersion" "${PRODUCT_VERSION_4}"
VIAddVersionKey /LANG=${LANG_ENGLISH} "ProductVersion" "${PRODUCT_VERSION}"
VIAddVersionKey /LANG=${LANG_ENGLISH} "LegalCopyright" "Copyright (c) 2026 OpenNoFrp Contributors"
VIAddVersionKey /LANG=${LANG_ENGLISH} "Comments" "OpenNoFrp Windows Desktop Installer"

; -----------------------------------------------------------------------------
; Localized Strings
; -----------------------------------------------------------------------------
LangString STR_DATADIR_TITLE ${LANG_SIMPCHINESE} "选择数据目录"
LangString STR_DATADIR_SUBTITLE ${LANG_SIMPCHINESE} "设置 OpenNoFrp 配置文件、凭据与日志的保存位置（支持非 C 盘）。"
LangString STR_DATADIR_LABEL ${LANG_SIMPCHINESE} "数据目录（保存 client.toml、凭据与运行日志）："
LangString STR_DATADIR_HINT ${LANG_SIMPCHINESE} "提示：安装程序将为该目录设置仅限 SYSTEM 与 Administrators 访问的 NTFS 权限，以保护客户端凭据安全。卸载时可选择保留此目录。"
LangString STR_DATADIR_BROWSE ${LANG_SIMPCHINESE} "浏览(&B)..."
LangString STR_DATADIR_BROWSE_TITLE ${LANG_SIMPCHINESE} "选择 OpenNoFrp 数据目录"
LangString STR_DATADIR_INVALID ${LANG_SIMPCHINESE} "数据目录路径无效，不能留空或直接选择磁盘根目录，请重新选择子目录。"

LangString STR_SEC_CORE ${LANG_SIMPCHINESE} "OpenNoFrp Desktop 主程序（必选）"
LangString STR_SEC_CORE_DESC ${LANG_SIMPCHINESE} "安装 OpenNoFrp Desktop 主程序（内置 Wintun 驱动组件与透明源 IP 协议栈）及许可证文件。"
LangString STR_SEC_STARTMENU ${LANG_SIMPCHINESE} "创建开始菜单快捷方式"
LangString STR_SEC_STARTMENU_DESC ${LANG_SIMPCHINESE} "在系统开始菜单中创建 OpenNoFrp Desktop 与卸载快捷方式。"
LangString STR_SEC_DESKTOP ${LANG_SIMPCHINESE} "创建桌面快捷方式"
LangString STR_SEC_DESKTOP_DESC ${LANG_SIMPCHINESE} "在桌面上创建 OpenNoFrp Desktop 快捷方式。"

LangString STR_WEBVIEW2_PROMPT ${LANG_SIMPCHINESE} "未检测到 Microsoft Edge WebView2 Evergreen 运行时。OpenNoFrp Desktop 图形界面依赖 WebView2 渲染。$\r$\n$\r$\n是否立即自动下载并安装官方 WebView2 运行时？$\r$\n• 点击「是」：在线下载并静默安装（推荐）$\r$\n• 点击「否」：跳过并继续安装（稍后可手动安装）$\r$\n• 点击「取消」：退出安装程序"
LangString STR_WEBVIEW2_DOWNLOADING ${LANG_SIMPCHINESE} "正在下载并安装 Microsoft Edge WebView2 运行时..."
LangString STR_WEBVIEW2_FAILED ${LANG_SIMPCHINESE} "自动安装 Microsoft Edge WebView2 运行时失败。将为您打开官方下载页面，您可手动安装后启动 OpenNoFrp Desktop。"

LangString STR_FINISH_LAUNCH ${LANG_SIMPCHINESE} "立即启动 OpenNoFrp Desktop（标准用户权限）"
LangString STR_FINISH_REGISTER_SERVICE ${LANG_SIMPCHINESE} "注册并启动 OpenNoFrpClient Windows 后台服务（推荐，支持透明源 IP 与开机后台守护）"
LangString STR_SERVICE_INSTALL_FAIL ${LANG_SIMPCHINESE} "注册 OpenNoFrpClient 后台服务返回非零状态，您稍后可在应用内「服务管理」中一键安装。"

LangString STR_UNINST_KEEP_DATA ${LANG_SIMPCHINESE} "是否保留位于以下目录的配置、客户端凭据与日志？$\r$\n$\r$\n$DataDir$\r$\n$\r$\n选择「是」保留数据以便重装或迁移（推荐）；选择「否」将删除 OpenNoFrp 配置文件与日志。"
LangString STR_UNINST_SHORTCUT ${LANG_SIMPCHINESE} "卸载 OpenNoFrp Desktop"
!if "${BUILD_ARCH}" == "arm64"
  LangString STR_ARM64_REQUIRED ${LANG_SIMPCHINESE} "此安装包为 ARM64 架构 Windows 构建，无法在当前系统架构上运行。"
!else
  LangString STR_X64_REQUIRED ${LANG_SIMPCHINESE} "此安装包为 64 位 Windows 构建，无法在 32 位系统上运行。"
!endif

; English strings
LangString STR_DATADIR_TITLE ${LANG_ENGLISH} "Choose Data Location"
LangString STR_DATADIR_SUBTITLE ${LANG_ENGLISH} "Choose where OpenNoFrp stores configs, credentials, and logs (non-C drives supported)."
LangString STR_DATADIR_LABEL ${LANG_ENGLISH} "Data Directory (client.toml, credentials, runtime logs):"
LangString STR_DATADIR_HINT ${LANG_ENGLISH} "Note: The installer restricts NTFS permissions on this folder to SYSTEM and Administrators to protect credentials. You can choose to keep this folder when uninstalling."
LangString STR_DATADIR_BROWSE ${LANG_ENGLISH} "&Browse..."
LangString STR_DATADIR_BROWSE_TITLE ${LANG_ENGLISH} "Select OpenNoFrp Data Directory"
LangString STR_DATADIR_INVALID ${LANG_ENGLISH} "Invalid data directory. Please select a valid subfolder rather than an empty path or drive root."

LangString STR_SEC_CORE ${LANG_ENGLISH} "OpenNoFrp Desktop Core (Required)"
LangString STR_SEC_CORE_DESC ${LANG_ENGLISH} "Install the OpenNoFrp Desktop executable (with embedded Wintun & gVisor stack) and license files."
LangString STR_SEC_STARTMENU ${LANG_ENGLISH} "Start Menu Shortcuts"
LangString STR_SEC_STARTMENU_DESC ${LANG_ENGLISH} "Create Start Menu shortcuts for OpenNoFrp Desktop and its uninstaller."
LangString STR_SEC_DESKTOP ${LANG_ENGLISH} "Desktop Shortcut"
LangString STR_SEC_DESKTOP_DESC ${LANG_ENGLISH} "Create a Desktop shortcut for OpenNoFrp Desktop."

LangString STR_WEBVIEW2_PROMPT ${LANG_ENGLISH} "Microsoft Edge WebView2 Evergreen Runtime was not detected. OpenNoFrp Desktop requires WebView2 for its UI.$\r$\n$\r$\nDownload and install the official WebView2 Runtime now?$\r$\n• Yes: Download and install silently (Recommended)$\r$\n• No: Continue without installing WebView2$\r$\n• Cancel: Abort installation"
LangString STR_WEBVIEW2_DOWNLOADING ${LANG_ENGLISH} "Downloading and installing Microsoft Edge WebView2 Runtime..."
LangString STR_WEBVIEW2_FAILED ${LANG_ENGLISH} "Automatic WebView2 installation failed. Opening the official Microsoft download page so you can install it manually."

LangString STR_FINISH_LAUNCH ${LANG_ENGLISH} "Launch OpenNoFrp Desktop (non-elevated)"
LangString STR_FINISH_REGISTER_SERVICE ${LANG_ENGLISH} "Register and start OpenNoFrpClient Windows SCM service (Recommended for transparent source IP & background daemon)"
LangString STR_SERVICE_INSTALL_FAIL ${LANG_ENGLISH} "Registering the OpenNoFrpClient service returned a non-zero exit code. You can install it later from the Services view inside the app."

LangString STR_UNINST_KEEP_DATA ${LANG_ENGLISH} "Keep existing OpenNoFrp configuration, credentials, and logs in:$\r$\n$\r$\n$DataDir$\r$\n$\r$\nClick Yes to preserve your data (Recommended), or No to remove OpenNoFrp configuration and log files."
LangString STR_UNINST_SHORTCUT ${LANG_ENGLISH} "Uninstall OpenNoFrp Desktop"
!if "${BUILD_ARCH}" == "arm64"
  LangString STR_ARM64_REQUIRED ${LANG_ENGLISH} "This installer targets Windows ARM64 and cannot run on the current system architecture."
!else
  LangString STR_X64_REQUIRED ${LANG_ENGLISH} "This installer targets 64-bit Windows and cannot run on a 32-bit OS."
!endif

; -----------------------------------------------------------------------------
; Helper Functions
; -----------------------------------------------------------------------------
Function CheckWebView2
  StrCpy $WebView2Installed "0"

  ; 1. Check 64-bit HKLM Evergreen runtime
  ${If} ${RunningX64}
    SetRegView 64
  ${EndIf}
  ReadRegStr $0 HKLM "SOFTWARE\Microsoft\EdgeUpdate\Clients\${WEBVIEW2_CLIENT_GUID}" "pv"
  ${If} $0 != ""
  ${AndIf} $0 != "0.0.0.0"
    StrCpy $WebView2Installed "1"
    Goto done
  ${EndIf}

  ; 2. Check 32-bit / WOW6432Node HKLM Evergreen runtime
  SetRegView 32
  ReadRegStr $0 HKLM "SOFTWARE\Microsoft\EdgeUpdate\Clients\${WEBVIEW2_CLIENT_GUID}" "pv"
  ${If} ${RunningX64}
    SetRegView 64
  ${EndIf}
  ${If} $0 != ""
  ${AndIf} $0 != "0.0.0.0"
    StrCpy $WebView2Installed "1"
    Goto done
  ${EndIf}

  ; 3. Check per-user HKCU Evergreen runtime
  ReadRegStr $0 HKCU "Software\Microsoft\EdgeUpdate\Clients\${WEBVIEW2_CLIENT_GUID}" "pv"
  ${If} $0 != ""
  ${AndIf} $0 != "0.0.0.0"
    StrCpy $WebView2Installed "1"
  ${EndIf}

done:
FunctionEnd

Function EnsureWebView2Runtime
  Call CheckWebView2
  ${If} $WebView2Installed == "1"
    Return
  ${EndIf}

  ${If} ${Silent}
    ; In silent mode, attempt unattended bootstrapper install without modal UI.
    Goto download_bootstrapper
  ${EndIf}

  MessageBox MB_YESNOCANCEL|MB_ICONINFORMATION "$(STR_WEBVIEW2_PROMPT)" /SD IDYES IDYES download_bootstrapper IDNO skip_webview2
  Abort

download_bootstrapper:
  InitPluginsDir
  DetailPrint "$(STR_WEBVIEW2_DOWNLOADING)"
  nsExec::ExecToLog `"$SYSDIR\WindowsPowerShell\v1.0\powershell.exe" -NoProfile -NonInteractive -ExecutionPolicy Bypass -Command "[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12; Invoke-WebRequest -UseBasicParsing -Uri '${WEBVIEW2_BOOTSTRAPPER_URL}' -OutFile '$PLUGINSDIR\MicrosoftEdgeWebview2Setup.exe'; $$sig = Get-AuthenticodeSignature -FilePath '$PLUGINSDIR\MicrosoftEdgeWebview2Setup.exe'; if ($$sig.Status -ne 'Valid' -or $$null -eq $$sig.SignerCertificate -or $$sig.SignerCertificate.Subject -notlike '*Microsoft*') { Remove-Item -LiteralPath '$PLUGINSDIR\MicrosoftEdgeWebview2Setup.exe' -Force -ErrorAction SilentlyContinue; exit 1 }"`
  Pop $0
  ${If} $0 == 0
  ${AndIf} ${FileExists} "$PLUGINSDIR\MicrosoftEdgeWebview2Setup.exe"
    nsExec::ExecToLog '"$PLUGINSDIR\MicrosoftEdgeWebview2Setup.exe" /silent /install'
    Pop $1
    Delete "$PLUGINSDIR\MicrosoftEdgeWebview2Setup.exe"
    Call CheckWebView2
    ${If} $WebView2Installed == "1"
      Return
    ${EndIf}
  ${Else}
    Delete "$PLUGINSDIR\MicrosoftEdgeWebview2Setup.exe"
  ${EndIf}

  ${Unless} ${Silent}
    MessageBox MB_OK|MB_ICONEXCLAMATION "$(STR_WEBVIEW2_FAILED)"
    ExecShell "open" "${WEBVIEW2_DOWNLOAD_PAGE}"
  ${EndUnless}

skip_webview2:
FunctionEnd

Function .onInit
  !if "${BUILD_ARCH}" == "arm64"
    ReadEnvStr $0 "PROCESSOR_ARCHITEW6432"
    ${If} $0 == ""
      ReadEnvStr $0 "PROCESSOR_ARCHITECTURE"
    ${EndIf}
    ${If} $0 != "ARM64"
      MessageBox MB_OK|MB_ICONSTOP "$(STR_ARM64_REQUIRED)"
      Abort
    ${EndIf}
  !else
    ${IfNot} ${RunningX64}
      MessageBox MB_OK|MB_ICONSTOP "$(STR_X64_REQUIRED)"
      Abort
    ${EndIf}
  !endif

  SetRegView 64
  SetShellVarContext all

  !insertmacro MUI_LANGDLL_DISPLAY

  ; Load previously configured DataDir if upgrading, else default to %ProgramData%\OpenNoFrp\client
  ReadRegStr $DataDir HKLM "${REG_APP_KEY}" "DataDir"
  ${If} $DataDir == "$$COMMONAPPDATA\OpenNoFrp\client"
  ${OrIf} $DataDir == ""
    StrCpy $DataDir "$APPDATA\OpenNoFrp\client"
  ${EndIf}

  ; Allow overriding DataDir via silent CLI flag: /DATADIR="D:\OpenNoFrpData"
  ${GetParameters} $0
  ${GetOptions} $0 "/DATADIR=" $1
  ${If} $1 != ""
    StrCpy $DataDir $1
  ${EndIf}

  StrCpy $WasServiceRunning "0"
FunctionEnd

; -----------------------------------------------------------------------------
; Custom Page: Data Directory Selection
; -----------------------------------------------------------------------------
Function DataDirPageCreate
  !insertmacro MUI_HEADER_TEXT "$(STR_DATADIR_TITLE)" "$(STR_DATADIR_SUBTITLE)"

  nsDialogs::Create 1018
  Pop $DataDirDialog
  ${If} $DataDirDialog == error
    Abort
  ${EndIf}

  ${NSD_CreateLabel} 0 8u 100% 14u "$(STR_DATADIR_LABEL)"
  Pop $DataDirLabel

  ${NSD_CreateText} 0 26u 78% 14u "$DataDir"
  Pop $DataDirText

  ${NSD_CreateButton} 80% 25u 20% 16u "$(STR_DATADIR_BROWSE)"
  Pop $DataDirBrowseBtn
  ${NSD_OnClick} $DataDirBrowseBtn DataDirBrowseClick

  ${NSD_CreateLabel} 0 50u 100% 42u "$(STR_DATADIR_HINT)"
  Pop $DataDirHintLabel

  nsDialogs::Show
FunctionEnd

Function DataDirBrowseClick
  ${NSD_GetText} $DataDirText $0
  nsDialogs::SelectFolderDialog "$(STR_DATADIR_BROWSE_TITLE)" "$0"
  Pop $1
  ${If} $1 != error
  ${AndIf} $1 != ""
    ${NSD_SetText} $DataDirText "$1"
  ${EndIf}
FunctionEnd

Function DataDirPageLeave
  ${NSD_GetText} $DataDirText $DataDir

  ; Strip single trailing backslash if path is longer than a drive root (e.g. D:\OpenNoFrp\)
  StrLen $0 $DataDir
  ${If} $0 > 3
    StrCpy $1 $DataDir 1 -1
    ${If} $1 == "\"
      IntOp $0 $0 - 1
      StrCpy $DataDir $DataDir $0
    ${EndIf}
  ${EndIf}

  ; Reject empty paths or bare drive roots (e.g. "C:" or "C:\")
  StrLen $0 $DataDir
  ${If} $DataDir == ""
  ${OrIf} $0 <= 3
    MessageBox MB_OK|MB_ICONEXCLAMATION "$(STR_DATADIR_INVALID)"
    Abort
  ${EndIf}
FunctionEnd

; -----------------------------------------------------------------------------
; Finish Page Actions
; -----------------------------------------------------------------------------
Function InstallAndStartService
  ; Register or update OpenNoFrpClient Windows SCM service with chosen DataDir
  nsExec::ExecToLog '"$INSTDIR\${APP_EXE_NAME}" service install -name ${SERVICE_NAME} -c "$DataDir\client.toml" -state-dir "$DataDir"'
  Pop $0
  ${If} $0 != 0
    ${Unless} ${Silent}
      MessageBox MB_OK|MB_ICONEXCLAMATION "$(STR_SERVICE_INSTALL_FAIL)"
    ${EndUnless}
    Return
  ${EndIf}

  ; Start the background daemon service (listens on Named Pipe immediately)
  nsExec::ExecToLog '"$INSTDIR\${APP_EXE_NAME}" service start -name ${SERVICE_NAME}'
  Pop $1
FunctionEnd

Function LaunchAppDeElevated
  ; Launch through Explorer shell so GUI inherits the standard (asInvoker) user token
  Exec '"$WINDIR\explorer.exe" "$INSTDIR\${APP_EXE_NAME}"'
FunctionEnd

!macro StopRunningDesktopApp
  nsExec::ExecToLog '"$SYSDIR\taskkill.exe" /IM "${APP_EXE_NAME}"'
  Pop $0
  ${If} $0 == 0
    Sleep 1200
    nsExec::ExecToLog '"$SYSDIR\taskkill.exe" /F /IM "${APP_EXE_NAME}"'
    Pop $0
    Sleep 300
  ${EndIf}
!macroend

; -----------------------------------------------------------------------------
; Install Sections
; -----------------------------------------------------------------------------
Section "$(STR_SEC_CORE)" SecCore
  SectionIn RO

  SetRegView 64
  SetShellVarContext all

  ; 1. Verify Microsoft Edge WebView2 Evergreen Runtime
  Call EnsureWebView2Runtime

  ; 2. If upgrading over an existing installation, stop running service & GUI gracefully
  nsExec::ExecToLog `"$SYSDIR\cmd.exe" /C ""$SYSDIR\sc.exe" query ${SERVICE_NAME} | "$SYSDIR\findstr.exe" /I "RUNNING""`
  Pop $0
  ${If} $0 == 0
    StrCpy $WasServiceRunning "1"
  ${EndIf}

  nsExec::ExecToStack '"$SYSDIR\sc.exe" query ${SERVICE_NAME}'
  Pop $0
  Pop $1
  ${If} $0 == 0
    IfFileExists "$INSTDIR\${APP_EXE_NAME}" 0 +3
      nsExec::ExecToLog '"$INSTDIR\${APP_EXE_NAME}" service stop -name ${SERVICE_NAME}'
      Pop $2
    nsExec::ExecToLog '"$SYSDIR\sc.exe" stop ${SERVICE_NAME}'
    Pop $2
    Sleep 1500
  ${EndIf}

  !insertmacro StopRunningDesktopApp

  ; 3. Prepare InstallDir and hardened DataDir (SYSTEM + Administrators only)
  CreateDirectory "$INSTDIR"
  CreateDirectory "$DataDir"
  CreateDirectory "$DataDir\logs"
  nsExec::ExecToLog '"$SYSDIR\icacls.exe" "$DataDir" /inheritance:r /grant:r "*S-1-5-18:(OI)(CI)F" /grant:r "*S-1-5-32-544:(OI)(CI)F"'
  Pop $0

  ; 4. Install application executable and Wintun license attribution
  SetOutPath "$INSTDIR"
  File "/oname=${APP_EXE_NAME}" "${APP_BINARY}"
  File "/oname=WINTUN-LICENSE.txt" "${WINTUN_LICENSE}"

  ; 5. Write uninstaller
  WriteUninstaller "$INSTDIR\uninstall.exe"

  ; 6. Persist install metadata and Add/Remove Programs registration
  WriteRegStr HKLM "${REG_APP_KEY}" "InstallDir" "$INSTDIR"
  WriteRegStr HKLM "${REG_APP_KEY}" "DataDir" "$DataDir"
  WriteRegStr HKLM "${REG_APP_KEY}" "Version" "${PRODUCT_VERSION}"
  WriteRegStr HKLM "${REG_APP_KEY}" "Arch" "${BUILD_ARCH}"

  WriteRegStr HKLM "${REG_UNINSTALL_KEY}" "DisplayName" "${PRODUCT_NAME}"
  WriteRegStr HKLM "${REG_UNINSTALL_KEY}" "DisplayVersion" "${PRODUCT_VERSION}"
  WriteRegStr HKLM "${REG_UNINSTALL_KEY}" "Publisher" "${PRODUCT_PUBLISHER}"
  WriteRegStr HKLM "${REG_UNINSTALL_KEY}" "URLInfoAbout" "${PRODUCT_WEB_SITE}"
  WriteRegStr HKLM "${REG_UNINSTALL_KEY}" "DisplayIcon" "$INSTDIR\${APP_EXE_NAME},0"
  WriteRegStr HKLM "${REG_UNINSTALL_KEY}" "InstallLocation" "$INSTDIR"
  WriteRegStr HKLM "${REG_UNINSTALL_KEY}" "UninstallString" '"$INSTDIR\uninstall.exe"'
  WriteRegStr HKLM "${REG_UNINSTALL_KEY}" "QuietUninstallString" '"$INSTDIR\uninstall.exe" /S'
  WriteRegDWORD HKLM "${REG_UNINSTALL_KEY}" "NoModify" 1
  WriteRegDWORD HKLM "${REG_UNINSTALL_KEY}" "NoRepair" 1

  ${GetSize} "$INSTDIR" "/S=0K" $0 $1 $2
  IntFmt $0 "0x%08X" $0
  WriteRegDWORD HKLM "${REG_UNINSTALL_KEY}" "EstimatedSize" "$0"

  ; 7. In silent upgrade mode, refresh & restart service automatically if it existed before
  ${If} ${Silent}
  ${AndIf} $WasServiceRunning == "1"
    Call InstallAndStartService
  ${EndIf}
SectionEnd

Section "$(STR_SEC_STARTMENU)" SecStartMenu
  SetShellVarContext all
  CreateDirectory "$SMPROGRAMS\${PRODUCT_NAME}"
  CreateShortCut "$SMPROGRAMS\${PRODUCT_NAME}\${PRODUCT_NAME}.lnk" "$INSTDIR\${APP_EXE_NAME}" "" "$INSTDIR\${APP_EXE_NAME}" 0
  CreateShortCut "$SMPROGRAMS\${PRODUCT_NAME}\$(STR_UNINST_SHORTCUT).lnk" "$INSTDIR\uninstall.exe" "" "$INSTDIR\uninstall.exe" 0
SectionEnd

Section "$(STR_SEC_DESKTOP)" SecDesktop
  SetShellVarContext all
  CreateShortCut "$DESKTOP\${PRODUCT_NAME}.lnk" "$INSTDIR\${APP_EXE_NAME}" "" "$INSTDIR\${APP_EXE_NAME}" 0
SectionEnd

!insertmacro MUI_FUNCTION_DESCRIPTION_BEGIN
  !insertmacro MUI_DESCRIPTION_TEXT ${SecCore} "$(STR_SEC_CORE_DESC)"
  !insertmacro MUI_DESCRIPTION_TEXT ${SecStartMenu} "$(STR_SEC_STARTMENU_DESC)"
  !insertmacro MUI_DESCRIPTION_TEXT ${SecDesktop} "$(STR_SEC_DESKTOP_DESC)"
!insertmacro MUI_FUNCTION_DESCRIPTION_END

; -----------------------------------------------------------------------------
; Clean Whitelist Uninstaller
; -----------------------------------------------------------------------------
Function un.onInit
  ${If} ${RunningX64}
    SetRegView 64
  ${EndIf}
  SetShellVarContext all

  !insertmacro MUI_UNGETLANGUAGE

  ReadRegStr $DataDir HKLM "${REG_APP_KEY}" "DataDir"
  ${If} $DataDir == "$$COMMONAPPDATA\OpenNoFrp\client"
  ${OrIf} $DataDir == ""
    StrCpy $DataDir "$APPDATA\OpenNoFrp\client"
  ${EndIf}
FunctionEnd

Section "Uninstall"
  ${If} ${RunningX64}
    SetRegView 64
  ${EndIf}
  SetShellVarContext all

  ; 1. Stop and uninstall OpenNoFrpClient Windows SCM service cleanly
  IfFileExists "$INSTDIR\${APP_EXE_NAME}" 0 fallback_sc_delete
    nsExec::ExecToLog '"$INSTDIR\${APP_EXE_NAME}" service uninstall -name ${SERVICE_NAME}'
    Pop $0
    ${If} $0 == 0
      Goto service_removed
    ${EndIf}

fallback_sc_delete:
  nsExec::ExecToLog '"$SYSDIR\sc.exe" stop ${SERVICE_NAME}'
  Pop $0
  Sleep 1500
  nsExec::ExecToLog '"$SYSDIR\sc.exe" delete ${SERVICE_NAME}'
  Pop $0

service_removed:
  ; 2. Gracefully close any running GUI/tray process before removing files
  !insertmacro StopRunningDesktopApp

  ; 3. Remove shortcuts and HKCU tray autostart entries (if set for current user)
  Delete "$DESKTOP\${PRODUCT_NAME}.lnk"
  Delete "$SMPROGRAMS\${PRODUCT_NAME}\${PRODUCT_NAME}.lnk"
  Delete "$SMPROGRAMS\${PRODUCT_NAME}\$(STR_UNINST_SHORTCUT).lnk"
  RMDir "$SMPROGRAMS\${PRODUCT_NAME}"

  DeleteRegValue HKCU "Software\Microsoft\Windows\CurrentVersion\Run" "OpenNoFrpDesktop"
  DeleteRegValue HKCU "Software\Microsoft\Windows\CurrentVersion\Run" "OpenNoFrp Desktop"

  ; 4. Whitelist removal of installed application files only (never RMDir /r on $INSTDIR)
  Delete "$INSTDIR\${APP_EXE_NAME}"
  Delete "$INSTDIR\${APP_EXE_NAME}.bak"
  Delete "$INSTDIR\*.bak"
  Delete "$INSTDIR\*.old.*"
  Delete "$INSTDIR\WINTUN-LICENSE.txt"
  Delete "$INSTDIR\uninstall.exe"
  RMDir "$INSTDIR"

  ; 5. Ask user whether to preserve %ProgramData%\OpenNoFrp\client (default: Yes / Keep)
  ${If} $DataDir != ""
  ${AndIf} ${FileExists} "$DataDir\*.*"
    ${Unless} ${Silent}
      MessageBox MB_YESNO|MB_ICONQUESTION|MB_DEFBUTTON1 "$(STR_UNINST_KEEP_DATA)" IDYES keep_data
        ; Whitelist delete of OpenNoFrp config, credential, pin, desktop state, and log files only
        Delete "$DataDir\client.toml"
        Delete "$DataDir\client_credentials.toml"
        Delete "$DataDir\server-pin.toml"
        Delete "$DataDir\desktop-state.json"
        Delete "$DataDir\vpn-leases.json"
        Delete "$DataDir\opennofrp-vpn.json"
        Delete "$DataDir\active-profile.json"
        Delete "$DataDir\wintun.dll"
        Delete "$DataDir\*.bak"
        Delete "$DataDir\*.old.*"
        RMDir /r "$DataDir\profiles"
        Delete "$DataDir\logs\client.log"
        Delete "$DataDir\logs\client.log.*"
        Delete "$DataDir\logs\daemon.log"
        Delete "$DataDir\logs\daemon.log.*"
        Delete "$DataDir\logs\update-restart.log"
        RMDir "$DataDir\logs"
        RMDir "$DataDir"
      keep_data:
    ${EndUnless}
  ${EndIf}

  ; 6. Remove registry keys
  DeleteRegKey HKLM "${REG_UNINSTALL_KEY}"
  DeleteRegKey HKLM "${REG_APP_KEY}"
  DeleteRegKey /ifempty HKLM "Software\OpenNoFrp"
SectionEnd
