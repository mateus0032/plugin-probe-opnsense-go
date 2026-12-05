//go:build !freebsd

package netmon

import "context"

func watchLinkEventsPlatform(ctx context.Context, _ func(LinkEvent)) error {
	<-ctx.Done()
	return nil
}
