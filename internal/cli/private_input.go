package cli

import "context"

func (c command) secret(ctx context.Context, args []string) error {
	if len(args) == 2 && args[0] == "prompt" {
		prompt, err := c.client.SecretPrompt(ctx, args[1])
		if err != nil {
			return err
		}
		return c.print(prompt)
	}
	if len(args) == 3 && args[0] == "status" {
		event, err := c.client.SecretReceipt(ctx, args[1], args[2])
		if err != nil {
			return err
		}
		return c.print(event)
	}
	return errUsage
}
