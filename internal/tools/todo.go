package tools

import (
	"context"
	"fmt"

	litodo "github.com/lilith/li/internal/todo"
)

func init() {
	register(Definition{
		Name:          "todowrite",
		Description:   "Create and maintain the session task list. Every call is authoritative: send the complete list of todos each time — omitted todos are removed. Use it to plan multi-step work, mark progress as you go (exactly one todo in_progress at a time), and record completion only after the work actually succeeded.",
		PromptSnippet: "Maintain the complete todo list atomically",
		PromptGuidelines: []string{
			"Use todowrite for work with three or more steps; send the full list on every call and keep exactly one todo in_progress.",
			"Mark a todo completed only after the implementation or verification it represents has actually succeeded.",
		},
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"todos": map[string]any{
					"type":        "array",
					"description": "The complete todo list. Every call replaces the previous list.",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"content": map[string]any{
								"type":        "string",
								"description": "Short description of the task.",
							},
							"status": map[string]any{
								"type":        "string",
								"enum":        []string{"pending", "in_progress", "completed", "cancelled"},
								"description": "Task status. cancelled removes the todo from the list.",
							},
							"priority": map[string]any{
								"type":        "string",
								"enum":        []string{"low", "medium", "high"},
								"description": "Optional priority.",
							},
						},
						"required": []string{"content", "status"},
					},
				},
			},
			"required": []string{"todos"},
		},
		Run: func(_ context.Context, args map[string]any, env Env) (string, error) {
			if env.Todos == nil {
				return "", fmt.Errorf("todo state is unavailable in this runtime")
			}
			raw, ok := args["todos"].([]any)
			if !ok {
				return "", fmt.Errorf("todowrite: `todos` must be an array of {content, status} objects")
			}
			input := litodo.SnapshotInput{}
			for i, item := range raw {
				obj, ok := item.(map[string]any)
				if !ok {
					return "", fmt.Errorf("todowrite: todos[%d] must be an object", i)
				}
				content := str(obj, "content")
				if content == "" {
					return "", fmt.Errorf("todowrite: todos[%d].content is required", i)
				}
				var status litodo.Status
				switch str(obj, "status") {
				case "pending":
					status = litodo.Pending
				case "in_progress":
					status = litodo.InProgress
				case "completed":
					status = litodo.Completed
				case "cancelled":
					continue // authoritative replace: omitting removes it
				default:
					return "", fmt.Errorf("todowrite: todos[%d].status must be pending, in_progress, completed or cancelled", i)
				}
				subject := content
				st := status
				input.Tasks = append(input.Tasks, litodo.TaskPatch{
					Key:     fmt.Sprintf("todo-%d", i+1),
					Subject: &subject,
					Status:  &st,
				})
			}
			details, err := env.Todos.Write(input)
			if err != nil {
				return "", err
			}
			return litodo.FormatForModel(details.State), nil
		},
	})
}
