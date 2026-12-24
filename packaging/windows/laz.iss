; Окно ставится для текущего пользователя без прав администратора, службу ставит само приложение.
[Setup]
AppId={{6C617A04-4C61-4A7A-9D51-2F6B0C7E13A4}
AppName=Laz
AppVersion={#Version}
DefaultDirName={localappdata}\Programs\Laz
PrivilegesRequired=lowest
DisableProgramGroupPage=yes
DisableDirPage=yes
OutputDir=..\..\build\dist
OutputBaseFilename=Laz-{#Version}-windows-x64-setup
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
SetupIconFile=..\..\build\laz.ico
UninstallDisplayIcon={app}\laz-gui.exe
Compression=lzma2
SolidCompression=yes
CloseApplications=yes
[Languages]
Name: "ru"; MessagesFile: "compiler:Languages\Russian.isl"
[Files]
Source: "..\..\build\windows\*"; DestDir: "{app}"; Flags: recursesubdirs ignoreversion
[Icons]
Name: "{autoprograms}\Laz"; Filename: "{app}\laz-gui.exe"
[Run]
Filename: "{app}\laz-gui.exe"; Description: "Запустить Laz"; Flags: nowait postinstall skipifsilent
[UninstallRun]
Filename: "{commonpf64}\Laz\service\laz.exe"; Parameters: "uninstall"; Verb: runas; Flags: shellexec waituntilterminated runhidden skipifdoesntexist; RunOnceId: "service"
