package contact

import "fmt"

func RenderContactForm(status string) string {
	return fmt.Sprintf(`<!doctype html><html lang="en"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Contact</title><style>
body{font-family:system-ui;margin:32px;background:#f6f7f9;color:#20242b}
form{width:600px;padding:24px;background:white;border:1px solid #c8cdd4}
.row{display:flex;gap:24px;margin-bottom:20px}label{width:80px}
input{width:440px;padding:10px}button{padding:10px 18px}
.status{white-space:nowrap;margin-bottom:20px}
</style></head><body><form><h1>Contact</h1>
<div class="status">%s</div>
<div class="row"><label>Name</label><input id="name" name="name"></div>
<div class="row"><label>Email</label><input id="email" name="email" type="email"></div>
<button type="submit">Save</button></form></body></html>`, status)
}
