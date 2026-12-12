package cli

import (
	"fmt"
	"strings"

	"github.com/bivlabs/biv/internal/protocol"
)

func (c command) completion(shell string) error {
	catalog := protocol.CommandCatalog()
	var roots []string
	for _, spec := range catalog {
		if spec.CLI.Name != "" {
			roots = append(roots, spec.CLI.Name)
		}
	}
	roots = append(roots, "--help", "--core-socket", "--capability-file", "--management-capability-file", "--session", "--continue", "--resume", "--workspace")
	var script strings.Builder
	switch shell {
	case "bash":
		script.WriteString(`# Biv commands, separate from runtime skill selection.
_biv_complete() {
    local i word command='' position=0 skip=0 options=1 candidates=''
    COMPREPLY=()
    for ((i=1; i<COMP_CWORD; i++)); do
        word=${COMP_WORDS[i]}
        if ((skip)); then skip=0; continue; fi
        if [[ -z $command ]]; then
            if ((options)); then
                case "$word" in
                    --core-socket|--capability-file|--management-capability-file|--session|--workspace|-core-socket|-capability-file|-management-capability-file|-session|-workspace) skip=1; continue ;;
                    --core-socket=*|--capability-file=*|--management-capability-file=*|--session=*|--workspace=*|-core-socket=*|-capability-file=*|-management-capability-file=*|-session=*|-workspace=*) continue ;;
                    --) options=0; continue ;;
                    -*) return ;;
                esac
            fi
            command=$word
        else
            case "$word" in -*) return ;; esac
            ((position+=1))
        fi
    done
    ((skip)) && return
    case "$command:$position" in
`)
		fmt.Fprintf(&script, "        :0) candidates='%s' ;;\n", strings.Join(roots, " "))
		for _, spec := range catalog {
			for index, values := range spec.CLI.Values {
				if len(values) != 0 {
					fmt.Fprintf(&script, "        %s:%d) candidates='%s' ;;\n", spec.CLI.Name, index, strings.Join(values, " "))
				}
			}
		}
		script.WriteString(`    esac
    while IFS= read -r word; do COMPREPLY+=("$word"); done < <(compgen -W "$candidates" -- "${COMP_WORDS[COMP_CWORD]}")
}
complete -F _biv_complete biv
`)
	case "zsh":
		script.WriteString(`#compdef biv
# Biv commands, separate from runtime skill selection.
_biv_complete() {
    local i word command='' position=0 skip=0 parse_options=1
    local -a candidates
    for ((i=2; i<CURRENT; i++)); do
        word=${words[i]}
        if ((skip)); then skip=0; continue; fi
        if [[ -z $command ]]; then
            if ((parse_options)); then
                case "$word" in
                    --core-socket|--capability-file|--management-capability-file|--session|--workspace|-core-socket|-capability-file|-management-capability-file|-session|-workspace) skip=1; continue ;;
                    --core-socket=*|--capability-file=*|--management-capability-file=*|--session=*|--workspace=*|-core-socket=*|-capability-file=*|-management-capability-file=*|-session=*|-workspace=*) continue ;;
                    --) parse_options=0; continue ;;
                    -*) return ;;
                esac
            fi
            command=$word
        else
            case "$word" in -*) return ;; esac
            ((position+=1))
        fi
    done
    ((skip)) && return
    case "$command:$position" in
`)
		fmt.Fprintf(&script, "        :0) candidates=(%s) ;;\n", strings.Join(roots, " "))
		for _, spec := range catalog {
			for index, values := range spec.CLI.Values {
				if len(values) != 0 {
					fmt.Fprintf(&script, "        %s:%d) candidates=(%s) ;;\n", spec.CLI.Name, index, strings.Join(values, " "))
				}
			}
		}
		script.WriteString(`    esac
    (( ${#candidates} )) && compadd -- "${candidates[@]}"
}
compdef _biv_complete biv
`)
	case "fish":
		script.WriteString(`# Biv commands, separate from runtime skill selection.
function __biv_candidates
    set -l words (commandline -opc)
    set -l command ''
    set -l position 0
    set -l skip 0
    set -l options 1
    for word in $words[2..-1]
        if test $skip = 1
            set skip 0
            continue
        end
        if test -z "$command"
            if test $options = 1
                switch $word
                    case --core-socket --capability-file --management-capability-file --session --workspace -core-socket -capability-file -management-capability-file -session -workspace
                        set skip 1
                        continue
                    case '--core-socket=*' '--capability-file=*' '--management-capability-file=*' '--session=*' '--workspace=*' '-core-socket=*' '-capability-file=*' '-management-capability-file=*' '-session=*' '-workspace=*'
                        continue
                    case --
                        set options 0
                        continue
                    case '-*'
                        return
                end
            end
            set command $word
        else
            if string match -q -- '-*' $word
                return
            end
            set position (math $position + 1)
        end
    end
    if test $skip = 1
        return
    end
    switch "$command:$position"
`)
		fmt.Fprintf(&script, "        case ':0'\n            printf '%%s\\n' %s\n", strings.Join(roots, " "))
		for _, spec := range catalog {
			for index, values := range spec.CLI.Values {
				if len(values) != 0 {
					fmt.Fprintf(&script, "        case '%s:%d'\n            printf '%%s\\n' %s\n", spec.CLI.Name, index, strings.Join(values, " "))
				}
			}
		}
		script.WriteString(`    end
end
complete -c biv -f -a '(__biv_candidates)'
`)
	default:
		return errUsage
	}
	_, err := fmt.Fprint(c.io.Out, script.String())
	return err
}
