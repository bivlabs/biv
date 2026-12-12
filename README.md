<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/biv-lockup-dark.svg">
    <source media="(prefers-color-scheme: light)" srcset="docs/assets/biv-lockup-light.svg">
    <img alt="Biv" src="docs/assets/biv-lockup-light.svg" width="180">
  </picture>
</p>

<p align="center">
  <b>State your intent. Biv figures out the steps, builds it, and checks what works.</b><br>
  Plain words first. Honest about what it checked and what it couldn't.
</p>

<p align="center">
  <a href="#install">Install</a> ·
  <a href="#first-run">First run</a> ·
  <a href="#more">More</a> ·
  <a href="README.ko.md">한국어</a>
</p>

> [!NOTE]
> **Public beta.** Biv works today and will still change. If something goes wrong, tell us in [Issues](https://github.com/bivlabs/biv/issues).

Open Biv in any folder on your Apple silicon Mac and say what you want in everyday words. Biv runs on this computer, works out the steps on its own, and tells you what changed in a way you don't need a technical background to follow.

### Plain words about what you get

<p>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/how-voice-en-dark.svg">
    <img src="docs/assets/how-voice-en-light.svg" width="640" alt="How Biv talks: your plain request goes through a plain-words pass (~70 common tech terms swapped, keeping your words, code, quotes, and file paths untouched) and returns three parts — What changed, What I checked, and What I couldn't confirm — with full technical details behind Ctrl+O.">
  </picture>
</p>

Biv leads with what changed for you—how to open it and what you can do now—and swaps common technical terms in its explanations for everyday phrases (keeping any terms you used yourself, and leaving code, quotes, and file paths untouched). At the end, it separates what it actually checked from what it couldn't confirm. Technical details stay one key away behind `Ctrl+O`, and you can switch the screen between English and Korean anytime with `/language`.

> **You:** `make the price list easier to read`\
> **Biv:** Open `price-list.html`: prices now sit in one column, cheapest first.\
> **What I checked** · Checked how it works · **What I couldn't confirm:** print layout

### It asks before big work

<p>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/how-interview-en-dark.svg">
    <img src="docs/assets/how-interview-en-light.svg" width="640" alt="How Biv checks your intent (screen only): small clear requests start at once; bigger requests with open choices or an empty folder show Quick check cards with a Recommended option, Write your own, and Esc Let Biv decide; for a feature or new product Biv confirms Did I get this right? before building and checking against what you agreed.">
  </picture>
</p>

Small, clear requests start right away. When a task is bigger and has open choices—or you're starting in an empty folder—Biv asks a few short questions first, one at a time, about what you'll actually see and use. Each question puts a **(Recommended)** choice first, lets you pick **Write your own...**, or press `Esc` for **Let Biv decide**. Before building a new feature or project, Biv shows a **Did I get this right?** summary—pick **Yes, go ahead**, or type what to adjust before anything changes.

> **You:** `make a booking page for my bakery`\
> **Quick check · 1:** Who will book? — `Regulars who walk in (Recommended)` · `Write your own...` · `Esc Let Biv decide`\
> **Did I get this right?** What I'll make · Who it's for · Done when → **Yes, go ahead**

### Memory you can see and change

<p>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/how-memory-en-dark.svg">
    <img src="docs/assets/how-memory-en-light.svg" width="640" alt="How Biv's memory works — when it saves, when it uses, and how you manage it. Saves when you ask (&quot;remember that ...&quot;, &quot;from now on ...&quot;) or quietly in the background when you switch chats or go quiet (never from Don't keep this conversation chats or requests run without the screen). With every request, Biv sends the standing notes that apply here (such as what you asked it to remember and the project's goals, limits and rules), plus any related notes it recalls. Notes can apply to this folder or everywhere. They are for reference, not permission to act. Only the related notes count toward &quot;Used N remembered notes · Ask what do you remember? to see them&quot;. Stale notes are marked &quot;may be outdated&quot;. Manage anytime: &quot;what do you remember?&quot; opens What Biv remembers with source, scope, and Change · Forget · Keep · Bring back; &quot;forget that ...&quot; forgets one (reversible); &quot;erase all memory&quot; previews, asks twice, and is permanent; Don't keep this conversation learns nothing new and removes on leave (7-day recovery). Kept under ~/.biv on this computer, readable by your account only, not encrypted.">
  </picture>
</p>

Biv remembers preferences when you ask (like `remember that ...`) and quietly learns in the background when you switch chats or go quiet, without interrupting you. With every request, Biv sends the standing notes that apply, such as what you asked it to remember and the project's goals, limits and rules. It also sends any related notes it recalls and tells you right in the reply how many it used (`Used N remembered notes`); standing notes are not counted there. New learned notes stay with that folder unless you ask to keep one everywhere, and everything stays on this computer, under `~/.biv`, in a file only your user account can read. It is not encrypted. Type `what do you remember?` on its own to open **What Biv remembers**, see where each note came from, and forget one (you can bring it back anytime). To erase everything for good, type `erase all memory` on its own and confirm twice. You can also ask Biv not to keep a conversation, which stops it from learning from that chat too.

> **You:** `what do you remember?`\
> **What Biv remembers:** *Use short tables for summaries* — `You said · This folder`\
> Pick **Forget** → `Forgotten. You can bring it back anytime.`

## Install

```sh
curl -fsSL https://github.com/bivlabs/biv/releases/latest/download/install.sh | sh
```

For Macs with Apple silicon. It installs Biv into `~/.biv` and goes straight on to `biv setup`. To build from a clone instead, see [Install and remove](docs/install-and-remove.md#build-from-a-clone).

## First run

1. **Finish `biv setup`.**
   ```sh
   biv setup
   ```
   The installer starts it for you, and running it again is safe. It gets Biv ready and offers to sign you in to ChatGPT, or to Claude through your installed Claude Code; you can also sign in later inside Biv with `/login`. When you sign in, what you type, what Biv reads to do the work (files, command output, web pages, pictures of the screen), the standing notes that apply and any related notes it recalls go to the company you signed in to, under your own account and its terms. Nothing goes to the Biv project ([details](SECURITY.md#security-model-in-short)).
2. **Open your folder and run `biv`.**
   ```sh
   cd your-project
   biv
   ```
   Opened in your home folder, Biv works in `~/Biv` rather than across all your files, and says so.
3. **Type what you want and press `Enter`.** `Ctrl+P` opens a result, `Ctrl+O` shows the details (`Esc` returns), and `?` in an empty box shows every key.

Everything Biv keeps on this computer is in `~/.biv`: its programs, your conversations, memory and sign-ins, its settings, unsent drafts and its skills.
To remove Biv, run `biv setup --login-start off` and `biv-core stop`, delete `~/.biv`, and delete the lines Biv marked in your shell start-up file ([step by step](docs/install-and-remove.md#remove-biv)).

## More

[This README](README.ko.md) and [Biv Core's](core/README.ko.md) also come in Korean; the guides under `docs/` are in English.

- [Biv Core](core/README.md) runs your work and keeps your sign-ins on this computer, so Biv keeps none of your credentials and closing the window never stops the work. Its [model slots](core/README.md#model-slots) are for advanced use.
- [Install and remove](docs/install-and-remove.md): building from a clone, what setup does, where things live, starting at login, repair, and the screen's look.
- [Safety and approvals](docs/safety.md): when Biv asks before a risky action, and what you can answer.
- Using Biv: [The screen and its keys](docs/tui.md) · [Commands](docs/commands.md) · [Sign-in](docs/auth.md) · [Skills](docs/skills.md) · [Making and editing images](docs/images.md) · [Models, effort and permissions](docs/models-and-permissions.md) · [Doctor](docs/doctor.md) · [Scripts and automation](docs/cli.md)
- How it works: [Working with Biv](docs/unified-work.md) · [Goal policy](docs/goal-policy.md) · [Closing intent comparison](docs/intent-comparison.md) · [Memory policy](docs/memory-policy.md) · [Memory reflection](docs/memory-reflection.md) · [Native work](docs/native-work.md) · [Runtime controls](docs/runtime-controls.md) · [Biv Core connection](docs/shared-runtime.md) · [Client contract](docs/client-interface.md) · [First-screen fields](docs/design-payloads.md)
- The project takes issues, not pull requests ([CONTRIBUTING.md](CONTRIBUTING.md)). Please report security problems privately, as [SECURITY.md](SECURITY.md) describes.
- Biv is licensed under the [Apache License 2.0](LICENSE.md). Copyright (c) 2026 DoYeon Kim. Commercial use, modification and redistribution are permitted under the license's terms. Third-party licenses are in [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).
