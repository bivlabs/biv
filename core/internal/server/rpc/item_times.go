package rpc

import (
	"github.com/bivlabs/biv/core/internal/core"
	"github.com/bivlabs/biv/core/internal/present"
	"github.com/bivlabs/biv/core/internal/service"
)

func itemTimes(engine *core.Engine, threads *service.Threads) Handler {
	if threads == nil {
		threads = service.NewThreads(engine, present.English)
	}
	return method(threads.ItemTimes)
}
