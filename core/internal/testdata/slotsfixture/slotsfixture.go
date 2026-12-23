package slotsfixture

const Recommended = `[
{"name":"plan","primary":{"provider":"anthropic","auth":"oauth","model":"claude-opus-5-6","effort":"xhigh"},"fallback":{"provider":"openai","auth":"oauth","model":"gpt-6.3-astra","effort":"xhigh"},"switch_at_percent":20,"stop_at_percent":3},
{"name":"work","primary":{"provider":"openai","auth":"oauth","model":"gpt-6.2-sol","effort":"xhigh"},"fallback":{"provider":"anthropic","auth":"oauth","model":"claude-sonnet-5-6","effort":"xhigh"},"switch_at_percent":20,"stop_at_percent":3},
{"name":"review","primary":{"provider":"anthropic","auth":"oauth","model":"claude-opus-5-6","effort":"xhigh"},"fallback":{"provider":"openai","auth":"oauth","model":"gpt-6.3-astra","effort":"xhigh"},"switch_at_percent":20,"stop_at_percent":3},
{"name":"light","primary":{"provider":"anthropic","auth":"oauth","model":"claude-haiku-5-5","effort":"high"},"fallback":{"provider":"openai","auth":"oauth","model":"gpt-6-luna","effort":"medium"},"switch_at_percent":20,"stop_at_percent":3},
{"name":"consult","primary":{"provider":"openai","auth":"oauth","model":"gpt-6.3-astra","effort":"max"},"fallback":{"provider":"anthropic","auth":"oauth","model":"claude-opus-5-6","effort":"xhigh"},"switch_at_percent":20,"stop_at_percent":3},
{"name":"engineering","primary":{"provider":"openai","auth":"oauth","model":"gpt-6.3-astra","effort":"xhigh"},"fallback":{"provider":"anthropic","auth":"oauth","model":"claude-opus-5-6","effort":"xhigh"},"switch_at_percent":20,"stop_at_percent":3},
{"name":"frontend","primary":{"provider":"anthropic","auth":"oauth","model":"claude-opus-5-6","effort":"xhigh"},"fallback":{"provider":"openai","auth":"oauth","model":"gpt-6.2-sol","effort":"xhigh"},"switch_at_percent":20,"stop_at_percent":3},
{"name":"design","primary":{"provider":"openai","auth":"oauth","model":"gpt-6.3-astra","effort":"xhigh"},"fallback":{"provider":"anthropic","auth":"oauth","model":"claude-opus-5-6","effort":"xhigh"},"switch_at_percent":20,"stop_at_percent":3},
{"name":"repair","primary":{"provider":"anthropic","auth":"oauth","model":"claude-opus-5-6","effort":"xhigh"},"fallback":{"provider":"openai","auth":"oauth","model":"gpt-6.3-astra","effort":"xhigh"},"switch_at_percent":20,"stop_at_percent":3},
{"name":"documents","primary":{"provider":"openai","auth":"oauth","model":"gpt-6.3-astra","effort":"high"},"fallback":{"provider":"anthropic","auth":"oauth","model":"claude-opus-5-6","effort":"xhigh"},"switch_at_percent":20,"stop_at_percent":3},
{"name":"research","primary":{"provider":"openai","auth":"oauth","model":"gpt-6.2-sol","effort":"high"},"fallback":{"provider":"anthropic","auth":"oauth","model":"claude-sonnet-5-6","effort":"high"},"switch_at_percent":20,"stop_at_percent":3},
{"name":"explore","primary":{"provider":"openai","auth":"oauth","model":"gpt-6-luna","effort":"high"},"fallback":{"provider":"anthropic","auth":"oauth","model":"claude-haiku-5-5","effort":"high"},"switch_at_percent":20,"stop_at_percent":3},
{"name":"visual-check","primary":{"provider":"anthropic","auth":"oauth","model":"claude-opus-5-6","effort":"xhigh"},"fallback":{"provider":"openai","auth":"oauth","model":"gpt-6.1-terra","effort":"high"},"switch_at_percent":20,"stop_at_percent":3}
]`
