package cmd

import (
	"fmt"

	"data-safe/app/global/variable"

	"github.com/spf13/cobra"
)

var versionCmd = &cobra.Command{
	Use:   "version",
	Short: "Print the version",
	Long:  `All software has versions.`,
	// 用于定义命令被执行时的具体操作
	Run: func(_ *cobra.Command, _ []string) {
		fmt.Println(variable.Version)
	},
}
