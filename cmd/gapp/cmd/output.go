package cmd

import "fmt"

const (
	colorReset  = "\033[0m"
	colorRed    = "\033[31m"
	colorGreen  = "\033[32m"
	colorYellow = "\033[33m"
	colorCyan   = "\033[36m"
	colorDim    = "\033[2m"
	colorBold   = "\033[1m"
)

func printOK(label string) {
	fmt.Printf("%s✓%s %s\n", colorGreen, colorReset, label)
}

func printErr(label, detail string) {
	fmt.Printf("%s✗%s %s\n", colorRed, colorReset, label)
	if detail != "" {
		fmt.Printf("%s    %s%s\n", colorDim, detail, colorReset)
	}
}

func printWarn(msg string) {
	fmt.Printf("%s!%s %s\n", colorYellow, colorReset, msg)
}

func printInfo(msg string) {
	fmt.Printf("%s  %s%s\n", colorDim, msg, colorReset)
}
