package artifactcheck

type Page struct {
	url, digest, server string
	stage               int
	outcome             string
	sequence            uint64
}

func (p *Page) Open(url, digest, server string) {
	reopened := p.stage == 3 && url == p.url && digest == p.digest && server == p.server
	*p = Page{url: url, digest: digest, server: server}
	if reopened {
		p.stage = 4
	}
}

func (p *Page) Act(url string, matching bool) {
	if url != p.url || p.stage != 1 || !matching {
		*p = Page{}
		return
	}
	p.stage = 2
}

func (p Page) Preparing(url string) bool { return p.url == url && p.stage == 1 }

func (p *Page) Wait(url, condition string, met bool, seq uint64) {
	if p.digest == "" || url != p.url {
		return
	}
	switch {
	case p.stage == 0 && condition == "text_gone" && met:
		p.stage = 1
	case p.stage == 2 && condition == "text" && met:
		p.stage = 3
	case p.stage == 4 && condition == "text":
		p.outcome = "fail"
		if met {
			p.outcome = "pass"
		}
		p.sequence = seq
	}
}

func (p Page) Result(digest string, after uint64) (string, uint64) {
	if digest != "" && p.digest == digest && p.outcome != "" && p.sequence > after {
		return p.outcome, p.sequence
	}
	return "unchecked", 0
}
