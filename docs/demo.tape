# Records docs/img/demo.gif. From the root of the source:
#
#   CGO_ENABLED=0 GOOS=linux go build -o docs/demo/better-acars-processor .
#   docker run --rm -v "$PWD:/vhs" ghcr.io/charmbracelet/vhs docs/demo.tape
#
# The messages in docs/demo/messages.jsonl are made up.
Output docs/img/demo.gif
Set Shell "bash"
Set FontSize 18
Set Width 1300
Set Height 560
Set Padding 20
Set TypingSpeed 40ms

Hide
Type "cd docs/demo && export PATH=$PWD:$PATH && sed s/NOW/$(date +%s)/ messages.jsonl > /tmp/m.jsonl && clear"
Enter
Sleep 1s
Show

Type "better-acars-processor -c config.yaml -dry-run -i < /tmp/m.jsonl"
Sleep 500ms
Enter
Sleep 6s
