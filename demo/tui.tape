# TUI tour on the seeded `busy` scenario; each Wait matches text only its target screen draws.

Output docs/images/tui.gif

Set Shell "bash"
Set FontFamily "Menlo"
Set FontSize 14
Set Width 1400
Set Height 600
Set Padding 18
Set WaitTimeout 30s
Set Framerate 15
Set TypingSpeed 40ms

Env COLORTERM "truecolor"

Hide
Type `dir=$(mktemp -d) && eval "$(go run ./cmd/tkseed -db $dir/tk.db busy)" && mkdir -p $dir/state/taime-keeper && echo '{"first":"2026-01-01T00:00:00Z","welcomed":"2026-01-01T00:00:00Z"}' > $dir/state/taime-keeper/coach.json && export XDG_STATE_HOME=$dir/state TK_OFFLINE=1 TK_ACTOR=you && clear` Enter
Sleep 8s
Type "./tk" Enter
Wait+Screen /Needs you/
Show
Sleep 2s

# Inbox: answer a question inline
Type "j"
Sleep 800ms
Type "r"
Wait+Screen /your answer/
Type "Fixed to the 14th, so the failover work moves up."
Sleep 800ms
Enter
Sleep 2s

# Goals: the Gantt, then one goal's detail
Type "2"
Wait+Screen /Launch readiness/
Sleep 2500ms
Type "+"
Sleep 1s
Type "+"
Sleep 2s
Type "0"
Sleep 1s
Type "j"
Sleep 400ms
Type "j"
Sleep 3s
Escape
Sleep 800ms

# Work, Sessions, Log
Type "3"
Sleep 2s
Type "j"
Sleep 1500ms
Type "4"
Sleep 2s
Type "j"
Sleep 1500ms
Type "5"
Sleep 2s
Type "j"
Sleep 2500ms

Hide
Type "q"
Sleep 300ms
