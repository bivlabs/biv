package runtools

import (
	_ "embed"
	"encoding/json"
	"strings"

	"github.com/bivlabs/biv/core/internal/provider"
)

//go:embed set_brief.md
var briefDescription string

//go:embed set_todo.md
var todoDescription string

//go:embed list_changes.md
var listChangesDescription string

//go:embed name_save_point.md
var nameSavePointDescription string

//go:embed undo_changes.md
var undoChangesDescription string

//go:embed keep_on_branch.md
var keepOnBranchDescription string

//go:embed combine_work.md
var combineWorkDescription string

//go:embed pick_trial.md
var pickTrialDescription string

func ChangeDefinitions(enabled, write, keep bool) []provider.Tool {
	if !enabled {
		return nil
	}
	defs := []provider.Tool{{Name: "list_changes", Description: strings.TrimSpace(listChangesDescription),
		Parameters: json.RawMessage(`{"type":"object","properties":{"files":{"type":"boolean"},"diff":{"type":"boolean"},"names":{"type":"boolean"}},"additionalProperties":false}`)},
		{Name: "name_save_point", Description: strings.TrimSpace(nameSavePointDescription),
			Parameters: json.RawMessage(`{"type":"object","properties":{"name":{"type":"string","minLength":1},"at":{"type":"string","enum":["` + SaveBefore + `","` + SaveAfter + `"]}},"required":["name"],"additionalProperties":false}`)}}
	if write {
		defs = append(defs, provider.Tool{Name: "undo_changes", Description: strings.TrimSpace(undoChangesDescription),
			Parameters: json.RawMessage(`{"type":"object","properties":{"turn_id":{"type":"string","minLength":1}},"required":["turn_id"],"additionalProperties":false}`)})
	}
	if write && keep {
		defs = append(defs, provider.Tool{Name: "keep_on_branch", Description: strings.TrimSpace(keepOnBranchDescription),
			Parameters: json.RawMessage(`{"type":"object","properties":{"name":{"type":"string","minLength":1,"maxLength":60}},"required":["name"],"additionalProperties":false}`)},
			provider.Tool{Name: "combine_work", Description: strings.TrimSpace(combineWorkDescription),
				Parameters: json.RawMessage(`{"type":"object","properties":{"branches":{"type":"array","minItems":1,"maxItems":8,"uniqueItems":true,"items":{"type":"string","pattern":"^biv/"}}},"required":["branches"],"additionalProperties":false}`)},
			provider.Tool{Name: "pick_trial", Description: strings.TrimSpace(pickTrialDescription),
				Parameters: json.RawMessage(`{"type":"object","properties":{"way":{"type":"string","pattern":"^[A-Za-z0-9_-]{1,80}$"}},"required":["way"],"additionalProperties":false}`)})
	}
	return defs
}

func LoopDefinitions(enabled bool) []provider.Tool {
	if !enabled {
		return nil
	}
	return []provider.Tool{
		{Name: "set_brief", Description: strings.TrimSpace(briefDescription), Parameters: json.RawMessage(`{
			"type":"object","properties":{
				"kind":{"type":"string","enum":["answer","plan_only","change"]},
				"goal":{"type":"string","minLength":1},
				"goal_id":{"type":"string","pattern":"^[A-Za-z0-9_-]{1,80}$"},
				"for_whom":{"type":"string","minLength":1},
				"done_when":{"type":"array","minItems":1,"maxItems":8,"items":{"type":"string","minLength":1}},
				"finish_ids":{"type":"array","uniqueItems":true,"description":"One stable ID per done_when outcome, in the same order.","items":{"type":"string","pattern":"^[A-Za-z0-9_-]{1,80}$"}},
				"checks":{"type":"array","maxItems":8,"description":"Before changing an artifact, bind its promised outcome to its finish ID, workspace file, and observable expected value. For a page on your own dev server, wait for expected text to be absent, click the named control or type and submit on it, wait for the text, open the same URL again and wait for the text again. Use the actual output, not a separate test page.","items":{"type":"object","properties":{
					"id":{"type":"string","description":"The matching finish_id."},"kind":{"type":"string","enum":["text","json","page","workbook","pdf"]},
					"target":{"type":"string","description":"Workspace-relative artifact path."},"expected":{"type":"string","description":"Exact text or JSON value, visible page text, decimal formula result, or text present on the PDF page."},
					"selector":{"type":"string","description":"JSON pointer (omit for root), accessible control name, sheet!cell, or 1-based PDF page, respectively."},
					"route":{"type":"string","description":"For a page served at a different mount path, its exact URL path beginning with /."}
				},"required":["id","kind","target","expected"],"additionalProperties":false}},
				"assumptions":{"type":"array","items":{"type":"string"}},
				"later":{"type":"array","maxItems":8,"description":"What the request leaves for a later time or out of this work.","items":{"type":"string","minLength":1}},
				"open_choices":{"type":"array","maxItems":8,"uniqueItems":true,"description":"Unresolved personal choice IDs from choice_details, most important first. Omit when settled.","items":{"type":"string","minLength":1,"pattern":"^[A-Za-z0-9_-]{1,80}$"}},
				"choice_details":{"type":"array","maxItems":32,"items":{"type":"object","properties":{
					"choice_id":{"type":"string","pattern":"^[A-Za-z0-9_-]{1,80}$"},
					"class":{"type":"string","enum":["scope","taste","use","business_rule","cost","technical","fact"]},
					"provenance":{"type":"string","enum":["unresolved","request","files","memory","technical_default"]},
					"reason":{"type":"string","minLength":1,"description":"Name the evidence and decision, or why this unresolved choice changes the result."},
					"recommended_option_id":{"type":"string","pattern":"^[A-Za-z0-9_-]{1,80}$","description":"Open choices only. Use this ID for the first option in ask_user."},
					"dependent_paths":{"type":"array","minItems":1,"maxItems":32,"items":{"type":"string"},"description":"Open choices only. Workspace-relative files or directories whose changes depend on this answer; use . only for the entire result."},
					"reference":{"type":"string","minLength":1,"maxLength":2048,"description":"Required for a taste choice from files or technical_default: the URL of a study reference read in this run, or the existing workspace-relative file it follows. Never invent one; without one, ask."}
				},"required":["choice_id","class","provenance","reason"],"additionalProperties":false}},
				"files_estimate":{"type":"integer","minimum":0},
				"scale":{"type":"string","enum":["small_change","feature","new_product"]},
				"unfamiliar":{"type":"array","uniqueItems":true,"items":{"type":"string","minLength":1}},
				"risky":{"type":"boolean"},
				"plan_page":{"type":"string","maxLength":1500},
				"learned":{"type":"array","items":{"type":"object","properties":{
					"item":{"type":"string","description":"Name from unfamiliar"},
					"takeaway":{"type":"string","minLength":1},
					"quote":{"type":"string","description":"Exact quotation from the source read","minLength":1}
				},"required":["item","takeaway","quote"],"additionalProperties":false}},
				"corrected":{"type":"array","maxItems":4,"description":"Only when the user corrects how you work in a way meant to hold in this project, not a one-off change to this result. The result's recall.corrections lists the corrections this project keeps; give the same correction its listed name, calling set_brief again if you chose another.","items":{"type":"object","properties":{
					"name":{"type":"string","maxLength":60,"pattern":"^[a-z0-9]+(-[a-z0-9]+)*$","description":"Topic in lowercase ASCII, such as report-order."},
					"rule":{"type":"string","maxLength":400,"description":"The limit as one English declarative sentence, such as: Reports in this project put the totals before the changes."},
					"quote":{"type":"string","minLength":1,"description":"The user's exact typed words of the correction."},
					"everywhere":{"type":"boolean","description":"Only when those words say it applies in every project."},
					"withdraw":{"type":"boolean","description":"When the user's words take back a kept correction named here."}
				},"required":["name","quote"],"additionalProperties":false}},
				"study":{"type":"object","properties":{
					"cases":{"type":"array","minItems":1,"maxItems":6,"items":{"type":"object","properties":{
						"name":{"type":"string","minLength":1,"maxLength":80},
						"takeaway":{"type":"string","minLength":1,"maxLength":240},
						"source":{"type":"string","minLength":1,"maxLength":2048},
						"departs":{"type":"object","properties":{
							"what":{"type":"string","minLength":1,"maxLength":80},
							"why":{"type":"string","minLength":1,"maxLength":160}
						},"required":["what","why"],"additionalProperties":false}
					},"required":["name","takeaway","source"],"additionalProperties":false}},
					"design":{"type":"object","properties":{
						"choice":{"type":"string","minLength":1,"maxLength":240},
						"why":{"type":"string","minLength":1,"maxLength":400},
						"rejected":{"type":"array","maxItems":3,"items":{"type":"string","minLength":1,"maxLength":160}}
					},"required":["choice","why"],"additionalProperties":false},
					"references":{"type":"array","minItems":1,"maxItems":12,"items":{"type":"object","properties":{
						"title":{"type":"string","minLength":1,"maxLength":160},
						"url":{"type":"string","minLength":1,"maxLength":2048,"pattern":"^https?://"},
						"date":{"type":"string","pattern":"^[0-9]{4}-[0-9]{2}-[0-9]{2}$"}
					},"required":["title","url"],"additionalProperties":false}}
				},"required":["cases","design","references"],"additionalProperties":false},
				"alternatives":{"type":"object","description":"A feature or new_product only: the ways you weighed. Never a question; go ahead with recommended.","properties":{
					"options":{"type":"array","minItems":2,"maxItems":3,"items":{"type":"object","properties":{
						"id":{"type":"string","pattern":"^[A-Za-z0-9_-]{1,80}$"},
						"approach":{"type":"string","minLength":1,"maxLength":80},
						"trade_off":{"type":"string","minLength":1,"maxLength":120,"description":"Its main trade-off."}
					},"required":["id","approach","trade_off"],"additionalProperties":false}},
					"recommended":{"type":"string","pattern":"^[A-Za-z0-9_-]{1,80}$","description":"The option ID the work follows."},
					"why":{"type":"string","minLength":1,"maxLength":160},
					"trial":{"type":"boolean","description":"true only when seeing each way is the best way for the user to choose (a look or a layout), and each way's result is a page file that opens without a running program: then give each way a quick trial helper (task_spawn trial_of) before the real work. Trials cost plan usage and time."},
					"by":{"type":"string","enum":["biv","person"],"description":"person only when the user picked it in their words."}
				},"required":["options","recommended","why","by"],"additionalProperties":false}
			},"required":["kind","goal","goal_id","for_whom","done_when","finish_ids","files_estimate"],"additionalProperties":false
		}`)},
		{Name: "set_todo", Description: strings.TrimSpace(todoDescription), Parameters: json.RawMessage(`{
			"type":"object","properties":{"items":{"type":"array","maxItems":64,"items":{
				"type":"object","properties":{
					"id":{"type":"string","minLength":1},
					"title":{"type":"string","minLength":1,"maxLength":256},
					"status":{"type":"string","enum":["pending","doing","done","dropped"]}
				},"required":["id","title","status"],"additionalProperties":false
			}}},"required":["items"],"additionalProperties":false
		}`)},
	}
}
