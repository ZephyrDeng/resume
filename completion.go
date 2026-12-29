package main

import (
	"errors"
	"fmt"
	"strings"
)

// All suggestions are constants or built-in harness names. Sourcing the
// scripts doesn't start resume, open the search index or query terminal APIs.
func completion(shell []string) error {
	if len(shell) != 1 {
		return errors.New("resume --completion bash|zsh|fish")
	}
	top := "--help -h --version --json --show -o --skill --hook --recall --rename --saved --images --completion --update agent: -agent: dir: -dir: branch: -branch: tool: -tool: type:tool -type:tool date:today date:yesterday date:week date:month -date:today"
	for _, a := range agents {
		top += " agent:" + a.name + " -agent:" + a.name
	}
	options := "--terminal --rename-only --cleanup-only --labels=false --move=false --cleanup=false --verbose --take-over-tmux --model"
	cases := [][2]string{
		{"*--terminal", "rex tmux wezterm kitty ghostty iterm2 terminal"},
		{"*--model", "haiku pi:"}, {"*--rename new*", "--cwd -c --name --window --"},
		{"*--rename watch*", options + " --interval"}, {"*--rename apply*", options + " --force"}, {"*--rename*", "apply watch new " + options + " --force"},
		{"*--saved save *", top[strings.Index(top, "agent:"):]}, {"*--saved edit *", top[strings.Index(top, "agent:"):]},
		{"*--saved run*", "--json"}, {"*--saved*", "list save edit delete run"},
		{"*--completion*", "bash zsh fish"}, {"*--images*", "--json --ocr --similar --session --describe --semantic --refresh"},
		{"*--role", "user assistant tool"}, {"*--show*", "--json --role --context --include-tools --include-subagents"},
		{"*--recall", "--jev"},
		{"*onboard* --set", "rank=local rank=manual rank=auto suggest=local suggest=gemma4 suggest=jev archive=off recap=install recap=shared recap=claude recap=agy pi=install agy=install"},
		{"*onboard --json", "--set"}, {"*onboard --set *", "--json"},
		{"*--json*", top + " project:. --metadata-only --all --limit --offset --include-subagents"},
		{"*--update*", "check rollback"},
		{"*onboard", "--set --week --json --jev-key --help"}, {"*", top + " onboard"},
	}
	var b strings.Builder
	switch shell[0] {
	case "bash", "zsh":
		bash := shell[0] == "bash"
		if bash {
			b.WriteString(`_resume() {
 local i words cur="${COMP_WORDS[COMP_CWORD]}" before="" prefix="" entry
 for ((i=1;i<COMP_CWORD;i++)); do before="$before ${COMP_WORDS[i]}"; done
 if [[ "$COMP_WORDBREAKS" == *:* ]]; then
  if [[ "$cur" == : ]]; then prefix="${COMP_WORDS[COMP_CWORD-1]}:"; cur=""
  elif [[ "${COMP_WORDS[COMP_CWORD-1]}" == : ]]; then prefix="${COMP_WORDS[COMP_CWORD-2]}:"; fi
 fi
`)
		} else {
			b.WriteString(`#compdef resume
_resume() {
 local before="${(j: :)words[1,CURRENT-1]}" candidates
`)
		}
		b.WriteString(" case \"$before\" in\n")
		for _, c := range cases {
			key := "candidates"
			if bash {
				key = "words"
			}
			fmt.Fprintf(&b, "  %s) %s='%s' ;;\n", strings.ReplaceAll(c[0], " ", "\\ "), key, c[1])
		}
		b.WriteString(" esac\n")
		if bash {
			b.WriteString(` COMPREPLY=()
 for entry in $words; do
  if [[ "$entry" == "$prefix$cur"* ]]; then COMPREPLY+=("${entry#"$prefix"}"); fi
 done
}
complete -F _resume resume
`)
		} else {
			b.WriteString(` compadd -- ${=candidates}
}
compdef _resume resume
`)
		}
	case "fish":
		b.WriteString("function __resume_choices\n switch (string join -- ' ' (commandline -opc))\n")
		for _, c := range cases {
			fmt.Fprintf(&b, " case '%s'\n  printf '%%s\\n' %s\n", c[0], c[1])
		}
		b.WriteString(" end\nend\ncomplete -c resume -f -a '(__resume_choices)'\n")
	default:
		return errors.New("expected bash, zsh or fish")
	}
	fmt.Print(b.String())
	return nil
}
