package im

import (
	"context"
	"strings"
)

// HintCommand implements /hint <clue>.
// It injects a non-interrupting clue into the active in-flight agent run via
// the existing agent SteerSink mechanism (drained at the next round boundary).
type HintCommand struct{}

func newHintCommand() *HintCommand { return &HintCommand{} }

func (c *HintCommand) Name() string { return "hint" }
func (c *HintCommand) Description() string {
	return "向运行中的排查/问答注入引导线索（不中断）"
}

func (c *HintCommand) Execute(_ context.Context, _ *CommandContext, args []string) (*CommandResult, error) {
	hint := strings.TrimSpace(strings.Join(args, " "))
	if hint == "" {
		return &CommandResult{
			Content: "用法：`/hint <补充线索>`\n\n示例：`/hint 重点查 xbroker.v2 队列积压与备机日志`（将在下一轮推理前热注入，不中断当前任务）。",
			Action:  ActionNone,
		}, nil
	}
	return &CommandResult{
		Content:  hint,
		Action:   ActionHint,
		HintText: hint,
	}, nil
}
