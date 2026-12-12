package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
)

type optionError struct {
	topic   string
	option  string
	problem string
}

func (e *optionError) Error() string {
	help := "'biv help'"
	if e.topic != "" {
		help = "'biv help " + e.topic + "'"
	}
	switch e.problem {
	case "unknown":
		return "unknown option " + e.option + "; use " + help
	case "value":
		return "option " + e.option + " needs a value; use " + help
	case "invalid":
		return "option " + e.option + " has an invalid value; use " + help
	}
	return "invalid options; use " + help
}

func parse(flags *flag.FlagSet, args []string, help io.Writer) error {
	usage := flags.Usage
	flags.Usage = func() {}
	flags.SetOutput(io.Discard)
	err := flags.Parse(args)
	flags.Usage = usage
	switch {
	case err == nil:
		return nil
	case errors.Is(err, flag.ErrHelp):
		flags.SetOutput(help)
		if usage != nil {
			usage()
		} else {
			fmt.Fprintf(help, "Usage of %s:\n", flags.Name())
			flags.PrintDefaults()
		}
		return err
	}
	topic, _, _ := strings.Cut(flags.Name(), " ")
	if topic == "biv" {
		topic = ""
	}
	return &optionError{topic: topic, option: optionOf(err), problem: problemOf(err)}
}

func problemOf(err error) string {
	switch msg := err.Error(); {
	case strings.HasPrefix(msg, "flag provided but not defined: "):
		return "unknown"
	case strings.HasPrefix(msg, "flag needs an argument: "):
		return "value"
	case strings.HasPrefix(msg, "invalid value "), strings.HasPrefix(msg, "invalid boolean value "):
		return "invalid"
	}
	return ""
}

func optionOf(err error) string {
	msg, name := err.Error(), ""
	switch {
	case strings.HasPrefix(msg, "flag provided but not defined: "):
		name = strings.TrimPrefix(msg, "flag provided but not defined: ")
	case strings.HasPrefix(msg, "flag needs an argument: "):
		name = strings.TrimPrefix(msg, "flag needs an argument: ")
	default:
		if i := strings.Index(msg, "\" for "); i >= 0 {
			name, _, _ = strings.Cut(strings.TrimPrefix(msg[i+len("\" for "):], "flag "), ":")
		}
	}
	if name = strings.TrimLeft(name, "-"); len(name) > 1 {
		return "--" + name
	} else if name != "" {
		return "-" + name
	}
	return ""
}
