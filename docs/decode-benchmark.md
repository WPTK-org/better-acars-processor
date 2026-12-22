# Measuring the decode time on a small computer

`BenchmarkTranslate` times what the program does to work out a message's
content, over made-up messages. It needs no config, network or other files, so
a test binary built on one computer can be copied to another and run there.

Build it in the repository's folder, with Go installed. For a 64-bit Raspberry
Pi OS:

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go test -c -o decode-bench ./internal/core
```

For a 32-bit one:

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go test -c -o decode-bench ./internal/core
```

In PowerShell, set the variables first, such as `$env:GOOS = 'linux'`. Then copy
`decode-bench` to the Pi and run it there:

```sh
./decode-bench -test.run '^$' -test.bench BenchmarkTranslate -test.benchtime 5000x -test.count 3
```

`ns/op` is the mean time for one message; 10,000,000 ns is 10 ms. The decoder
is loaded before the timing starts. Real messages vary more than the made-up
ones: long `H1` reports take several times the mean.
