package cli

import "context"

func (c command) compare(ctx context.Context, args []string) error {
	if len(args) != 2 {
		return errUsage
	}
	comparison, err := c.client.Compare(ctx, args[0], args[1])
	if err != nil {
		return err
	}
	return c.print(comparison)
}
