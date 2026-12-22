# Windows

better-acars-processor runs as a Windows service by itself. You do not need a
wrapper.

## Downloading

The program is not code-signed, so Windows may warn that it is from an unknown
publisher. Check that the file is the one the release built before you run it.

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

1. Make a folder, such as `C:\better-acars-processor`, and put the program and
   your `config.yaml` in it. Rename the download to
   `better-acars-processor.exe` (`-arm64.exe` is for ARM computers).
2. Check the config in a terminal:

   ```powershell
   cd C:\better-acars-processor
   .\better-acars-processor.exe -check -c config.yaml
   ```

3. In PowerShell run as administrator, create and start the service:

   ```powershell
   New-Service -Name better-acars-processor `
     -BinaryPathName '"C:\better-acars-processor\better-acars-processor.exe" -c "C:\better-acars-processor\config.yaml"' `
     -StartupType Automatic
   Start-Service better-acars-processor
   ```

4. Restart it if it fails:

   ```powershell
   sc.exe failure better-acars-processor reset= 86400 actions= restart/5000/restart/30000/restart/60000
   sc.exe failureflag better-acars-processor 1
   ```

The service works in the program's folder and writes its log to
`better-acars-processor.log` beside the config file. `-log C:\path\file.log` in
`-BinaryPathName` chooses another file. At each start a log over 10 MB is
renamed to `.log.old`; restart the service now and then if it grows large.

Use full paths in `-BinaryPathName`, and after changing the config:

```powershell
Restart-Service better-acars-processor
Get-Content C:\better-acars-processor\better-acars-processor.log -Tail 50 -Wait
```

`Stop-Service` lets messages being processed finish, then closes the database.
When Windows shuts down it may not wait that long.

To remove it: `Stop-Service better-acars-processor`, then
`sc.exe delete better-acars-processor`.

## Account and secrets

`New-Service` runs the program as `LocalSystem`, which can do anything on the
computer. To give it less, let the built-in `LocalService` account write the
folder and run as it:

```powershell
icacls C:\better-acars-processor /grant "NT AUTHORITY\LocalService:(OI)(CI)M"
sc.exe config better-acars-processor obj= "NT AUTHORITY\LocalService"
Restart-Service better-acars-processor
```

A service does not see the variables of your terminal, so `${VAR}` in the config
is empty unless the variable is set for the whole computer. A `file:` value is
the simpler way to keep a secret out of the config, such as
`URL: file:discord_webhook.txt` (relative to the config file's folder). Limit
who can read that file.

## WinSW

If you already use [WinSW](https://github.com/winsw/winsw), it can run the
program as any other console program: give it the full path of the `.exe`, `-c`
with the full path of the config, and a stop timeout of 30 seconds. It is not
needed, and problems with it belong to WinSW.
