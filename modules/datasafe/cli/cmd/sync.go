package cmd

import (
	"github.com/spf13/cobra"
)

var taskID int64

var rootCmd = &cobra.Command{
	// 应用名称
	Use: "cobra-cli",
	// 应用简短描述
	Short: "A generator for Cobra based Applications",
	// 应用详细描述
	Long: `Cobra is a CLI library for Go that empowers applications.
This application is a tool to generate the needed files
to quickly create a Cobra application.`,
}

// Execute 用于执行根命令 rootCmd
func Execute() error {
	return rootCmd.Execute()
}

func init() {
	rootCmd.PersistentFlags().Int64VarP(&taskID, "taskid", "", 0, "")
	// 用于添加子命令
	rootCmd.AddCommand(versionCmd)
	rootCmd.AddCommand(encryptionCmd)
}
