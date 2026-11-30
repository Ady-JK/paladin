package codex

import "context"

// Goal is a thread's long-running objective.
type Goal struct {
	Objective   string `json:"objective"`
	Status      string `json:"status"`
	TokenBudget *int64 `json:"tokenBudget"`
	TokensUsed  int64  `json:"tokensUsed"`
	TimeUsedSec int64  `json:"timeUsedSeconds"`
}

// GetGoal reads the thread's goal (nil when it has none).
func (c *Client) GetGoal(ctx context.Context, threadID string) (*Goal, error) {
	var res struct {
		Goal *Goal `json:"goal"`
	}
	if err := c.Call(ctx, "thread/goal/get", map[string]any{"threadId": threadID}, &res); err != nil {
		return nil, err
	}
	return res.Goal, nil
}

// SetGoal sets the objective, or only the status when objective is empty.
func (c *Client) SetGoal(ctx context.Context, threadID, objective, status string) (*Goal, error) {
	params := map[string]any{"threadId": threadID}
	if objective != "" {
		params["objective"] = objective
	}
	if status != "" {
		params["status"] = status
	}
	var res struct {
		Goal *Goal `json:"goal"`
	}
	if err := c.Call(ctx, "thread/goal/set", params, &res); err != nil {
		return nil, err
	}
	return res.Goal, nil
}

// ClearGoal removes the thread's goal.
func (c *Client) ClearGoal(ctx context.Context, threadID string) error {
	return c.Call(ctx, "thread/goal/clear", map[string]any{"threadId": threadID}, nil)
}
