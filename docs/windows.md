# Windows

better-acars-processor runs as a Windows service by itself. You do not need a
wrapper.

## Downloading

The program is not code-signed, so Windows may warn that it is from an unknown
publisher. Check that the file is the one the release built before you run it.

There is no release to download yet. Until there is, build it yourself with the
commands in step 5.

1. Download the `.exe` and `SHA256SUMS` from the
   [releases page](https://github.com/WPTK-org/better-acars-processor/releases).
2. Compare the checksum. The two lines must show the same value:

   ```powershell
   (Get-FileHash .\better-acars-processor-windows-amd64.exe -Algorithm SHA256).Hash.ToLower()
   Select-String windows-amd64 .\SHA256SUMS
   ```

3. With the [GitHub CLI](https://cli.github.com) you can also check which
   workflow run built it:

   ```powershell
   gh attestation verify .\better-acars-processor-windows-amd64.exe -R WPTK-org/better-acars-processor
   ```

4. **SmartScreen** ("Windows protected your PC"): once the checksum matches,
   choose **More info** > **Run anyway**, or clear the download mark with
   `Unblock-File .\better-acars-processor-windows-amd64.exe`.
5. **Microsoft Defender** sometimes flags unsigned Go programs by mistake. Do
   not turn Defender off. You can report the file at
   <https://www.microsoft.com/wdsi/filesubmission>, or build it yourself with
   [Go](https://go.dev/dl/):

   ```powershell
   git clone https://github.com/WPTK-org/better-acars-processor
   cd better-acars-processor
   go build .
   ```

## Install as a service

The service can read your keys and, unless you change its account, can do
anything on the computer. A folder made in `C:\` can be changed by every user of
the computer, so lock it (step 3) before you create the service.

1. Make a folder, such as `C:\better-acars-processor`, with a `data` folder in
   it. Put the program and your `config.yaml` in the folder. Rename the download
   to `better-acars-processor.exe` (`-arm64.exe` is for ARM computers). If you
   use the database, keep it in `data`:

   ```yaml
   ACARSProcessorSettings:
     Database:
       Enabled: true
       SQLiteDatabasePath: C:\better-acars-processor\data\messages.db
   ```

2. Check the config in a terminal:

   ```powershell
   cd C:\better-acars-processor
   .\better-acars-processor.exe -check -c config.yaml
   ```

3. In PowerShell **run as administrator**, give the folder to administrators and
   Windows only. The numbers are the built-in Administrators group and `SYSTEM`,
   and work in every language of Windows:

   ```powershell
   $dir = 'C:\better-acars-processor'
   icacls $dir /setowner "*S-1-5-32-544" /T
   icacls $dir /reset /T
   icacls $dir /inheritance:r /grant:r "*S-1-5-32-544:(OI)(CI)F" "*S-1-5-18:(OI)(CI)F"
   icacls $dir
   ```

   The last command should list only those two. From now on, edit `config.yaml`
   with an editor run as administrator, and run the commands below in the same
   window.

4. Create and start the service:

   ```powershell
   New-Service -Name better-acars-processor `
     -BinaryPathName '"C:\better-acars-processor\better-acars-processor.exe" -c "C:\better-acars-processor\config.yaml" -log "C:\better-acars-processor\data\better-acars-processor.log"' `
     -StartupType Automatic
   Start-Service better-acars-processor
   ```

5. Restart it if it fails:

   ```powershell
   sc.exe failure better-acars-processor reset= 86400 actions= restart/5000/restart/30000/restart/60000
   sc.exe failureflag better-acars-processor 1
   ```

The service works in the program's folder and writes its log to the `-log` file
(without `-log`, beside the config file). At each start a log over 10 MB is
renamed to `.log.old`; restart the service now and then if it grows large. If
the service cannot open its log file it stops without writing anything, so check
that the folder exists and that the service's account can write to it.

Use full paths in `-BinaryPathName`, and after changing the config:

```powershell
Restart-Service better-acars-processor
Get-Content C:\better-acars-processor\data\better-acars-processor.log -Tail 50 -Wait
```

`Stop-Service` lets messages being processed finish, then closes the database.
When Windows shuts down it may not wait that long.

To remove it: `Stop-Service better-acars-processor`, then
`sc.exe delete better-acars-processor`.

## Account and secrets

`New-Service` runs the program as `LocalSystem`, which can do anything on the
computer. To give it less, run it as the built-in `LocalService` account
(`*S-1-5-19`). After step 3, let that account read the folder, so it cannot
replace the program, and write only the folders it needs: `data` (the database
and the log) and `config`, the folder that holds `config.yaml`. The web
interface keeps `config.draft.yaml`, `config.previous.yaml`, `auth.json`,
`setup-code.txt` and the `recording` folder there too (see [The web
interface](#the-web-interface)).

The order matters. `icacls` fails on a folder that does not exist yet, so make
`config` and move `config.yaml` into it before the `grant` on it. After step 3
(which ran `icacls /reset /T`, so every folder in it inherits from `$dir`), the
first `grant` on `$dir` passes down to the folders in it, new and old, so the
other two lines add the right to write on top of the right to read. The service's
`-c` has to name the moved file. `sc.exe` is quoting-sensitive for that, so set
the command line in the registry instead, with the service stopped, as one
single-quoted string (this keeps the inner quotes in Windows PowerShell 5.1 and in
PowerShell 7, and paths with spaces):

```powershell
Stop-Service better-acars-processor
New-Item -ItemType Directory "$dir\config"
Move-Item "$dir\config.yaml" "$dir\config\config.yaml"
icacls $dir /grant "*S-1-5-19:(OI)(CI)RX"
icacls "$dir\data" /grant "*S-1-5-19:(OI)(CI)M"
icacls "$dir\config" /grant "*S-1-5-19:(OI)(CI)M"
sc.exe config better-acars-processor obj= "NT AUTHORITY\LocalService"
Set-ItemProperty 'HKLM:\SYSTEM\CurrentControlSet\Services\better-acars-processor' -Name ImagePath -Value '"C:\better-acars-processor\better-acars-processor.exe" -c "C:\better-acars-processor\config\config.yaml" -log "C:\better-acars-processor\data\better-acars-processor.log"'
Start-Service better-acars-processor
```

Everything else, including the program, stays read only for the service. An
account that can write the config can change where messages are sent, which is
why the interface has a login. The database and the log must be in `data`, as
above.

A service does not see the variables of your terminal, so `${VAR}` in the config
is empty unless the variable is set for the whole computer. A `file:` value is
the simpler way to keep a secret out of the config, such as
`URL: file:discord_webhook.txt` (relative to the config file's folder). Kept in
the locked folder, only administrators and the service can read it.

## The web interface

The program listens on `127.0.0.1:15580`, so the interface is at
<http://127.0.0.1:15580> on the computer that runs the service. To change it,
put `-listen` (`-listen 127.0.0.1:8080`, or `-listen 0.0.0.0:15580` for the LAN)
in the service's `-BinaryPathName`, after `-c "..."`, or set `ACARS_PROCESSOR_LISTEN`
for the whole computer. `-profile-port` goes in the same place, and is for
debugging only. Reaching it from the LAN sends the password over plain `http`:
see [install.md](install.md#first-start) first.

The setup code is in the log file and in `setup-code.txt` beside `config.yaml`.
The interface keeps `auth.json`, `config.draft.yaml`, `config.previous.yaml` and a
`recording` folder there too, and rewrites `config.yaml` when you Apply. So the
account that runs the service must be able to **write the folder that holds
`config.yaml`**, not only `data`. To keep the program itself read only, put the
config in its own folder, as [Account and secrets](#account-and-secrets) does, and
use `-c "C:\better-acars-processor\config\config.yaml"` in the service's
arguments. Anyone who can sign in to the interface can do what the config can do:
see [SECURITY.md](SECURITY.md).

The program gives `auth.json`, `setup-code.txt`, the draft, the previous config
and everything under `recording` an access list of its own account, `SYSTEM` and
Administrators, and no inherited entries. A `config.yaml` that Apply writes keeps
the access list it has, and so does `auth.json` when `-reset-password` changes it.
The database file gets the same when the program makes it. When the program runs
as `LocalService`, its own account is `LocalService`, so the files it writes
are not readable by the account you edit the config with, unless that is an
administrator: use an administrator's editor, as in step 3. At start it warns
when the config folder can be read by Users or Everyone: remove them from the
folder's list, as in step 3.

Keep the config folder on a local NTFS disk. Where the login cannot be made private,
the program starts but refuses to set a password. See [Files and
permissions](install.md#files-and-permissions).

## WinSW

If you already use [WinSW](https://github.com/winsw/winsw), it can run the
program as any other console program: give it the full path of the `.exe`, `-c`
with the full path of the config, and a stop timeout of 120 seconds. It is not
needed, and problems with it belong to WinSW. Lock the folder that holds it
and the program as in step 3.
