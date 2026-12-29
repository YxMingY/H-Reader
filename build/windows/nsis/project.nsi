Unicode true

####
## Please note: Template replacements don't work in this file. They are provided with default defines like
## mentioned underneath.
## If the keyword is not defined, "wails_tools.nsh" will populate them.
## If they are defined here, "wails_tools.nsh" will not touch them. This allows you to use this project.nsi manually
## from outside of Wails for debugging and development of the installer.
## 
## For development first make a wails nsis build to populate the "wails_tools.nsh":
## > wails build --target windows/amd64 --nsis
## Then you can call makensis on this file with specifying the path to your binary:
## For a AMD64 only installer:
## > makensis -DARG_WAILS_AMD64_BINARY=..\..\bin\app.exe
## For a ARM64 only installer:
## > makensis -DARG_WAILS_ARM64_BINARY=..\..\bin\app.exe
## For a installer with both architectures:
## > makensis -DARG_WAILS_AMD64_BINARY=..\..\bin\app-amd64.exe -DARG_WAILS_ARM64_BINARY=..\..\bin\app-arm64.exe
####
## The following information is taken from the wails_tools.nsh file, but they can be overwritten here.
####
## !define INFO_PROJECTNAME    "my-project" # Default "hreader"
## !define INFO_COMPANYNAME    "My Company" # Default "My Company"
## !define INFO_PRODUCTNAME    "My Product Name" # Default "My Product"
## !define INFO_PRODUCTVERSION "1.0.0"     # Default "0.1.0"
## !define INFO_COPYRIGHT      "(c) Now, My Company" # Default "© 2026, My Company"
###
## !define PRODUCT_EXECUTABLE  "Application.exe"      # Default "${INFO_PROJECTNAME}.exe"
## !define UNINST_KEY_NAME     "UninstKeyInRegistry"  # Default "${INFO_COMPANYNAME}${INFO_PRODUCTNAME}"
####
## !define REQUEST_EXECUTION_LEVEL "admin"            # Default "admin"  see also https://nsis.sourceforge.io/Docs/Chapter4.html
####
## Include the wails tools
####
!include "wails_tools.nsh"

# The version information for this two must consist of 4 parts
; Numeric version resources require four components.
!ifndef HREADER_FILE_VERSION
    !define HREADER_FILE_VERSION "1.5.1.0"
!endif
VIProductVersion "${HREADER_FILE_VERSION}"
VIFileVersion    "${HREADER_FILE_VERSION}"

VIAddVersionKey "CompanyName"     "${INFO_COMPANYNAME}"
VIAddVersionKey "FileDescription" "${INFO_PRODUCTNAME} Installer"
VIAddVersionKey "ProductVersion"  "${INFO_PRODUCTVERSION}"
VIAddVersionKey "FileVersion"     "${INFO_PRODUCTVERSION}"
VIAddVersionKey "LegalCopyright"  "${INFO_COPYRIGHT}"
VIAddVersionKey "ProductName"     "${INFO_PRODUCTNAME}"

# Enable HiDPI support. https://nsis.sourceforge.io/Reference/ManifestDPIAware
ManifestDPIAware true

!include "MUI.nsh"

!define MUI_ICON "..\icon.ico"
!define MUI_UNICON "..\icon.ico"
# !define MUI_WELCOMEFINISHPAGE_BITMAP "resources\leftimage.bmp" #Include this to add a bitmap on the left side of the Welcome Page. Must be a size of 164x314
!define MUI_FINISHPAGE_NOAUTOCLOSE # Wait on the INSTFILES page so the user can take a look into the details of the installation steps
!define MUI_ABORTWARNING # This will warn the user if they exit from the installer.

!insertmacro MUI_PAGE_WELCOME # Welcome to the installer page.
# !insertmacro MUI_PAGE_LICENSE "resources\eula.txt" # Adds a EULA page to the installer
!insertmacro MUI_PAGE_DIRECTORY # In which folder install page.
!insertmacro MUI_PAGE_INSTFILES # Installing page.
!insertmacro MUI_PAGE_FINISH # Finished installation page.

!insertmacro MUI_UNPAGE_INSTFILES # Uninstalling page

!insertmacro MUI_LANGUAGE "English" # Set the Language of the installer

## The following two statements can be used to sign the installer and the uninstaller. The path to the binaries are provided in %1
#!uninstfinalize 'signtool --file "%1"'
#!finalize 'signtool --file "%1"'

Name "${INFO_PRODUCTNAME}"
OutFile "..\..\..\bin\${INFO_PROJECTNAME}-${ARCH}-installer.exe" # Name of the installer's file.
ShowInstDetails show

!if "${WAILS_INSTALL_SCOPE}" == "user"
    !define INSTALL_ROOT HKCU
!else
    !define INSTALL_ROOT HKLM
!endif

# Only reuse absolute drive paths containing the installed application.
Function TryInstallDir
    StrCpy $1 $0 2 1
    StrCmp $1 ":\" 0 done
    StrLen $1 $0
    IntCmp $1 3 done done
    IfFileExists "$0\${PRODUCT_EXECUTABLE}" 0 done
    StrCpy $INSTDIR "$0"
done:
FunctionEnd

Function .onInit
    !insertmacro wails.checkArchitecture
    # Preserve an explicit /D= override. Set the default only after detection.
    StrCmp $INSTDIR "" 0 finished
    SetRegView 64
    ReadRegStr $0 ${INSTALL_ROOT} "${UNINST_KEY}" "InstallLocation"
    Call TryInstallDir
    StrCmp $INSTDIR "" 0 finished

    # Older Wails installers wrote a bare icon path and a quoted uninstall path.
    ReadRegStr $2 ${INSTALL_ROOT} "${UNINST_KEY}" "DisplayIcon"
    ${GetParent} "$2" $0
    StrCmp $2 "$0\${PRODUCT_EXECUTABLE}" 0 tryUninstaller
    Call TryInstallDir
    StrCmp $INSTDIR "" 0 finished

tryUninstaller:
    ReadRegStr $2 ${INSTALL_ROOT} "${UNINST_KEY}" "UninstallString"
    StrCpy $3 $2 -1 1
    ${GetParent} "$3" $0
    StrCmp $2 '$\"$0\uninstall.exe$\"' 0 fallback
    Call TryInstallDir
    StrCmp $INSTDIR "" 0 finished

fallback:
    StrCpy $INSTDIR "$PROGRAMFILES64\${INFO_COMPANYNAME}\${INFO_PRODUCTNAME}"
finished:
FunctionEnd

Section
    !insertmacro wails.setShellContext

    ; The helper never supplies an installation path. Only update the
    ; registered machine installation, keeping shortcuts and uninstaller.
    ${GetParameters} $R0
    ClearErrors
    ${GetOptions} $R0 "/HREADERUPDATE" $R1
    IfErrors normalInstall
    IfSilent 0 updateFailed
    SetRegView 64
    ReadRegStr $R0 ${INSTALL_ROOT} "${UNINST_KEY}" "InstallLocation"
    StrCmp $R0 "" updateFailed
    StrCmp $R0 $INSTDIR 0 updateFailed
    IfFileExists "$INSTDIR\${PRODUCT_EXECUTABLE}" 0 updateFailed
    SetOutPath "$INSTDIR"
    ClearErrors
    GetTempFileName $R2 "$INSTDIR"
    IfErrors updateFailed
    Delete "$R2"
    CreateDirectory "$R2"
    IfErrors updateFailed
    SetOutPath "$R2"
    IfErrors updateFailed
    SetOverwrite try
    !insertmacro wails.files
    SetOverwrite on
    IfErrors updateCleanup
    IfFileExists "$R2\${PRODUCT_EXECUTABLE}" 0 updateCleanup
    SetOutPath "$INSTDIR"
    ; Keep the current exe in place until the replacement is fully extracted.
    System::Call 'kernel32::CopyFileW(w "$INSTDIR\${PRODUCT_EXECUTABLE}", w "$R2\previous.exe", i 1) i .r0'
    StrCmp $0 0 updateCleanup
    System::Call 'kernel32::MoveFileExW(w "$R2\${PRODUCT_EXECUTABLE}", w "$INSTDIR\${PRODUCT_EXECUTABLE}", i 9) i .r0'
    StrCmp $0 0 updateCleanup
    ClearErrors
    WriteRegStr ${INSTALL_ROOT} "${UNINST_KEY}" "DisplayVersion" "${INFO_PRODUCTVERSION}"
    IfErrors rollback
    Delete "$R2\previous.exe"
    RMDir "$R2"
    SetErrorLevel 0
    Goto installed

rollback:
    System::Call 'kernel32::MoveFileExW(w "$R2\previous.exe", w "$INSTDIR\${PRODUCT_EXECUTABLE}", i 9) i .r0'
    StrCmp $0 0 updateFailed
updateCleanup:
    SetOutPath "$INSTDIR"
    Delete "$R2\previous.exe"
    Delete "$R2\${PRODUCT_EXECUTABLE}"
    RMDir "$R2"
updateFailed:
    SetErrorLevel 1
    Abort

normalInstall:
    !insertmacro wails.webview2runtime

    SetOutPath $INSTDIR
    
    !insertmacro wails.files

    CreateShortcut "$SMPROGRAMS\${INFO_PRODUCTNAME}.lnk" "$INSTDIR\${PRODUCT_EXECUTABLE}"
    CreateShortCut "$DESKTOP\${INFO_PRODUCTNAME}.lnk" "$INSTDIR\${PRODUCT_EXECUTABLE}"

    !insertmacro wails.associateFiles
    !insertmacro wails.associateCustomProtocols
    
    !insertmacro wails.writeUninstaller
    WriteRegStr ${INSTALL_ROOT} "${UNINST_KEY}" "InstallLocation" "$INSTDIR"
installed:
SectionEnd

Section "uninstall" 
    !insertmacro wails.setShellContext

    RMDir /r "$AppData\${PRODUCT_EXECUTABLE}" # Remove the WebView2 DataPath

    RMDir /r $INSTDIR

    Delete "$SMPROGRAMS\${INFO_PRODUCTNAME}.lnk"
    Delete "$DESKTOP\${INFO_PRODUCTNAME}.lnk"

    !insertmacro wails.unassociateFiles
    !insertmacro wails.unassociateCustomProtocols

    !insertmacro wails.deleteUninstaller
SectionEnd
