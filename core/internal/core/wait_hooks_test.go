package core

import "time"

func ShortenWindowLookupForTest(e *Engine, d time.Duration) { e.waits.windowLookup = d }

func ShortenPlanReadForTest(e *Engine, d time.Duration) { e.waits.planRead = d }
