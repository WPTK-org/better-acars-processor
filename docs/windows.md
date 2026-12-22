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
(`*S-1-5-19`). After step 3, let that account read the folder and write only
`data`, so it cannot replace the program or change the config:

```powershell
icacls $dir /grant "*S-1-5-19:(OI)(CI)RX"
icacls "$dir\data" /grant "*S-1-5-19:(OI)(CI)M"
sc.exe config better-acars-processor obj= "NT AUTHORITY\LocalService"
Restart-Service better-acars-processor
```

The database and the log must then be in `data`, as above.

A service does not see the variables of your terminal, so `${VAR}` in the config
is empty unless the variable is set for the whole computer. A `file:` value is
the simpler way to keep a secret out of the config, such as
`URL: file:discord_webhook.txt` (relative to the config file's folder). Kept in
the locked folder, only administrators and the service can read it.

## WinSW

If you already use [WinSW](https://github.com/winsw/winsw), it can run the
program as any other console program: give it the full path of the `.exe`, `-c`
with the full path of the config, and a stop timeout of 30 seconds. It is not
needed, and problems with it belong to WinSW. Lock the folder that holds it
and the program as in step 3.
