# Records assets/demo.gif, the demo in the README, with https://github.com/charmbracelet/vhs.
# It needs memoryctl on PATH and MEMORY_DATABASE_URL set to a new, empty database
# where "memoryctl init" has run, so that item ids start at 1. From the repository root:
#
#   vhs assets/demo.tape

Output assets/demo.gif

Set Shell "bash"
Set FontSize 22
Set Width 1280
Set Height 620
Set Padding 28
Set Theme "Catppuccin Mocha"
Set TypingSpeed 28ms
Set Framerate 20

Type "# Monday: Claude Code records a decision, and why"
Enter
Sleep 700ms
Type "memoryctl decision --project acme-api --created-by claude \"
Enter
Type "  --title 'Rate-limit per API key with a token bucket' \"
Enter
Type "  --body 'Per key, not per IP: customers share NAT egress.'"
Sleep 500ms
Enter
Sleep 2500ms

# Claude's other records, off screen.
Hide
Type "clear; memoryctl blocker --project acme-api --created-by claude --title 'Staging Redis is shared with the billing service' >/dev/null"
Enter
Type "memoryctl task --project acme-api --created-by claude --title 'Add a 429 response test for the bulk endpoint' >/dev/null"
Enter
Type "memoryctl checkpoint --project acme-api --created-by claude --title 'Rate limiter in place, load test blocked' >/dev/null"
Enter
Sleep 1500ms
Type "clear"
Enter
Sleep 500ms
Show

Type "# It also leaves a blocker, a task and a checkpoint."
Enter
Sleep 1s
Type "# Tuesday: Codex starts cold on the same task"
Enter
Sleep 700ms
Type "memoryctl context --project acme-api --query 'rate limit' --format text"
Sleep 500ms
Enter
Sleep 7s
