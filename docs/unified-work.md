# Working with Biv

Ask for the result you want. “Add this paragraph to the guide and leave the rest
alone” is enough for Biv to inspect the guide, make the edit within its
grants, and check that the old text is intact. You do not need to pick a second
model, approve a separate plan or assign someone to check the document.

**An explanation or a plan is a deliverable in its own right.** Ask “Where
would this paragraph fit, and why?” and Biv should answer without changing
the guide. Ask for a plan only and it can consult read-only sources and describe
the proposed changes and checks. When command tools are granted, it may use
them to establish necessary environment facts; those commands are real actions,
not a read-only sandbox. It does not carry out the proposed implementation or
send another agent to do so.

## What stays fixed when the approach changes

Your words, corrections, limits and promised outcomes take precedence over
Biv's assumptions. It can change its method within the existing scope,
budget and approvals. For an unfamiliar fact or a recurring failure, it checks
current sources instead of retrying on the same assumptions. If it is blocked
before making an edit, it says the document is still unchanged, what prevented
the edit, and what would let it proceed.

One Biv remains responsible even if a model changes or an independent
review is useful. A child receives a bounded assignment; its findings are
evidence to inspect, not permission to change the task. When context is
shortened or you resume, Biv checks the original request, later directions
and effects already recorded before continuing. A stopped task stays stopped
until you ask to resume. Memory and confirmed lessons inform judgment, not
authority.

## What you hear back

The conversation shows meaningful progress, questions, failures and results.
Tool calls, arguments, counts and raw output stay in the execution record.
The model's streamed thinking and answer text remain visible as they arrive.
Finished thinking leaves no character-count row; its original text stays in
the expanded record. A small work indicator alternates between existing muted
and mode colors on the screen's regular tick. It remains visible during answer
streaming and stops for completed, failed or cancelled work, a stop request,
a required user decision or a lost connection. It is an activity signal, not
a progress percentage. `BIV_MOTION=off` keeps it static.
Generated images and result paths remain available in the conversation.
An answer about code or commands keeps that code intact.

Page Up or Home pauses following the live conversation so you can read earlier
paragraphs. New chunks do not move that reading position. Thinking that was
streaming when you paused remains readable there even after it finishes.
End or Esc returns to live following without stopping the work or losing your
draft. Tool details stay closed unless you open them.

While a tool runs, the status describes the observed activity: preparing changes,
applying them, finding an executable, checking a page, or waiting for a result.
Preparing arguments does not mean a file has already changed. The same primary
agent should explain what it found before editing and what it will check after
editing, alongside the relevant work; no separate reporting model is called.

Press `Ctrl+O` to open the execution record. `Esc` returns to the previous conversation position; opening or
closing the record does not run tools or call a model. A child record returns
to its parent's display and scroll position.

For a multi-step task, Biv briefly states the intended result before work
and explains meaningful changes in its approach. Simple questions need no
opening ceremony. Explanations follow your substantive input language or an
explicit language request. Quoted logs, code, paths and a short “OK” do not
change it. Original execution records keep their original text. Built-in work
status and failure wording supports English and Korean.

Biv starts with what changed for you, in your language. It distinguishes
what it observed from what it suspects. For the guide edit, useful evidence is
that the requested paragraph is in place and the previous text is unchanged;
an unrelated passing test establishes neither. Paths, commands and limitations
follow the result when they help you check it.

Biv handles technical decisions you have already entrusted to it. If the
guide's audience is undecided and the choice matters, it explains who would
gain or lose access, recommends an option and asks for your decision. Choosing
an audience is not permission to publish the guide.
