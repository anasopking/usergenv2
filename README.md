# usergen

Edits usernames you give it into new ones, using two kinds of knowledge:

- **Own knowledge**, which you teach it by training on your own lists of
  usernames.
- **Claude knowledge**, built in: how real email-style usernames are made,
  the kind people end up with once `john.smith` is long taken. It is always
  there, and never mixes with yours.

Every edit looks like a real username that is likely still free: lowercase,
with no decorations like `its`, `lil`, `xX…Xx`, `playz` or `.io`, and never
as plain as `johnkevin` or `emma2008`. That holds whichever knowledge you
edit with (see [Unique email style](#unique-email-style)).

It handles millions of usernames in seconds by using every CPU core.

```sh
go build -o usergen .
./usergen
```

```
  1 - Training (your own knowledge)
  2 - Edit
  3 - Knowledge info
  4 - Settings
  5 - Clear own knowledge
  6 - History (usernames never given twice)
  0 - Exit
> 2
Shortest length (3-24) [3]: 8
Longest length (8-24) [24]: 14
Which knowledge?
  1 - Own
  2 - Claude
  3 - Both
Choose 1-3 [3]: 2
How many usernames do you want (like 100M, 1.5M, 250k, or max) [1M]: 20
File: mine.txt
Editing  [██████████████████████████████] 100%  20 of 20
Saved 20 edited usernames (8-14 characters) to edited_20.txt in 54ms
```

`mine.txt` held `maria.garcia92`, `tobiaslindqvist`, `itsnoah2004`,
`xXShadowXx`, `kevin.hollis` and `dariwex07`; `edited_20.txt` holds
`kayla.garcia92`, `maria.garcia76`, `tobiasgentry`, `thanhlindqvist`,
`philip2004`, `abril2004`, `kevin.goddard`, `ayesha.hollis`, `dariwex96`,
`dariwex1608` and so on. `itsnoah2004` lost its `its` (and `noah2004` alone is
too plain to keep); `xXShadowXx` became `shadow`, too short for 8-14.

1. **Training** learns from a file of usernames (one per line) into your own
   knowledge, saved in `usergen.model`. Each run adds to it rather than
   starting over (see [How training learns](#how-training-learns)).
2. **Edit** asks, in order: the shortest and longest length; which
   knowledge (own, Claude's, or both); and how many usernames you want, like
   `100M`, `1.5M`, `250k`, `5000` or `max`. Then it asks for the file, makes
   that many from the usernames in it, and saves them to
   `edited_<count>.txt`. Pressing Enter keeps the answer in brackets, which
   is always your last one (see [How many](#how-many)).
3. **Knowledge info** shows what both knowledges contain.
4. **Settings** changes how the other options work (below).
5. **Clear own knowledge** deletes your own knowledge after you type `yes`.
   Claude's built-in knowledge stays.
6. **History** shows how many usernames have been given out, adds a list
   you already have to it, or clears it (see [History](#history)).

## How many

Edit makes exactly as many usernames as you ask for, using every username
in the list. Each gets an equal share: for 100M from a list of 1M, 100
each. Some can't make their share (a name the knowledge knows little
about), so the others make up for them, in rounds:

1. Each username that has more is asked for four times as many, up to
   1,000, with the knowledge that knows it best.
2. Then every username gets every edit **both** knowledges can make of
   it: every learned word and number swapped into every part, and 200
   endings written by each model.
3. Then the model may write 1,000, then 5,000 endings, for just the
   usernames still giving new ones.

```
Editing  [█████████████████████░░░░░░░░░]  73%  14,633,610 of 20,000,000
14,633,610 of 20,000,000 made so far. 5,366,390 more to make, so asking each username that has more for up to 80 edits.
Editing  [██████████████████████████████] 100%  20,000,000 of 20,000,000
Saved 20,000,000 edited usernames (3-24 characters) to edited_20000000.txt in 10.8s
```

The bar counts usernames actually made. With the [history](#history)
holding usernames, each round's bar counts its edits, the history check
gets a bar of its own, and a line says how many were new. Each round
makes enough extra for what the history left out of the last one, so
most runs need one or two history checks.

If the knowledge can't make that many from the list, Edit makes all it
finds and says so:

```
Made 19,993,706 of the 20,000,000 asked for: that is all the new edits (3-24 characters) the knowledge could find in this list. ...
```

`max` makes one full pass of step 2 for every username: quick, and
usually hundreds per username. Step 3 keeps finding more, ever more
slowly, so only a number asked for, which tells it when to stop, goes
that deep: from a list of 100,000, `max` made 80M in about a minute, and
asking for 150M made 150M in under 4 minutes.

### Saved as email addresses, shuffled

Each saved username gets `@hotmail.com` added, and they are saved in
random order:

```
maxime.walter@hotmail.com
pamela.lockwood340@hotmail.com
charlottevalentina05@hotmail.com
```

The [history](#history) keeps them without the ending, so they are still
never given again, whatever ending you use. Change the ending, or turn it
or the shuffle off, in Settings (15 and 16), or with `-suffix` and
`-shuffle`. Lists with endings can be edited or added to the history as
they are: everything from the `@` on is left out.

Making 100M takes about 1.2 GB of memory, to keep every username distinct;
more if it has to go deep for few usernames.

## Claude knowledge

Rather than a list of anyone's real accounts, it is the patterns that real,
still-free email-style usernames follow, measured on a sample of them and
keeping every shape that made up at least 5% of it:

| Share | Shape | Examples |
|------:|-------|----------|
| 26% | nicknames and blends of names, mostly with a number | `dariwex2006`, `brandy2011`, `tobiasski`, `kristofer91` |
| 18% | a first name and a less common surname, run together, sometimes with a number, a digit or an initial between | `tobiaslindqvist`, `ivan7okafor`, `saragwinslow08` |
| 18% | a first name and a less common surname with a dot, `_` or `-` | `maya.thorne`, `leo_quigley`, `nina.ashby` |
| 10% | a first name and a 3-4 digit number or a date | `rosalind4318`, `tariq_0912` |
| 10% | a first name and initials or a short surname | `yusuf.tk`, `greta.hol`, `omar.a.j` |
| 9% | two first names | `amir.helena` |
| 9% | a first name and a common surname, now and then with a number | `ines.carter`, `leo_hayes27` |

Almost all are lowercase, half end in a number (a birth year, 2-4 digits, a
date, or a favourite like `123` or `007`), and half have no separator.
Prefixes and suffixes (`its`, `lil`, `mr`, `xX…Xx`, `playz`, `boi`, `mom`,
`.io`) were under 5% of the sample and are left out, and so are brand and
game names and crude words.

The names come from about 2,850 first names and nicknames (more often ones
common in English- and Spanish-speaking countries) and 150 common and
4,430 less common last names, from Europe, the Americas, Africa, the
Middle East and South and East Asia. The knowledge is learned from 500,000
usernames built this way, in about a second when first needed, and Edit
swaps in every one of the 21,000 words it learns: the 3,000 most common
of each kind in every `max` pass, and the rest at random in the deeper
rounds a number asked for may need.

```
> 3
Own knowledge
  Nothing learned yet. Choose 1 - Training to teach it.
Claude knowledge (built in)
  Email-style  494,238 usernames, 21,397 words; most common: scott, grant, hudson, carter, ross, thomas
```

## Unique email style

Plain usernames are almost all taken, and decorated ones look like gamer
tags. So while **Unique email style** is on (it is by default), every edit,
from either knowledge:

- is lowercase;
- has no decorations (prefixes like `its`, `lil`, `mr`, `the`, `super`,
  suffixes like `playz`, `boi`, `kid`, `pro`, `man`, `mom`, `tv`, wrappers
  like `xX…Xx`, endings like `.io`): they are taken off each username before
  it is edited (`its.Mike_99` → `mike_99`, `xXShadowXx` → `shadow`,
  `tacoman2004` → `taco2004`), and edits that would have them are dropped.
  Names are left alone, so `coleman`, `theresa` and `samking` stay;
- is not plain: not a name on its own (`stefan`), not a very common name
  with a birth year or up to two digits (`emma2008`, `john92`), and not two
  very common names or an initial and one (`johnkevin`, `john.smith`,
  `jsmith`).

Uncommon names pass (`kevin.hollis`, `jason4471`), so your own knowledge
still edits in its own style, just without decorations or plain results.
Turn it off in Settings, or with `-unique=false`, to edit any style.

## History

usergen remembers every username Edit has saved, and never
gives one again: not in the same file, not when you edit another list
later, not a year later. You don't have to do anything; it is on by default.

```
Saved 660,265 edited usernames (3-24 characters) to edited_660265.txt in 1.4s (skipped 132,790 given before)
```

It doesn't keep the usernames, only a tiny fingerprint of each, sorted and
compressed into `usergen.history`. That takes about 2 bytes per username
instead of the 15 a list of them does, and it is read from disk rather than
memory, so it works on an ordinary computer however big it gets:

| Usernames remembered | List of them | History | Checking a run |
|---:|---:|---:|---:|
| 100 million | 2.8 GB | about 0.3 GB | under a second |
| 7 billion | about 100 GB | about 15-20 GB | about 15 s on 4 cores |

**Already have a big file of usernames you've given out?** Choose
6 - History, then 1, and give it the file (or run
`usergen history import FILE`). It reads any size, 100 million usernames
in about 15 seconds, and afterwards you can delete the file.

**Digits.** By default `john.smith92` and `john.smith93` are different
names, so both can be given. Turn on *Same name with other digits counts as
given* in Settings (or use `-same-digits`) and once one is given, the
name with any other digits, or none, is never given. The history keeps
both kinds of fingerprint, so you can switch at any time.

A fingerprint never misses a username given before. Very rarely two
usernames share one, and a new name is skipped as if given: about once in
40,000 names when the history holds 7 billion, and less often when it
holds fewer.

## Settings

Choose a number to change a setting; on/off settings flip straight away, and
Knowledge cycles through own, claude and both. Settings are saved to
`usergen.settings.json` and remembered next time; Edit's answers update
them too.

```
Settings (saved in usergen.settings.json)
  Training
    1  Context length for a new model (1-8)           3
    2  Save rejected usernames to a file              off
    3  Dry run: learn nothing, just report            off
  Edit
    4  How many usernames (like 100M, or max)         1M
    5  Shortest length (3-24)                         3
    6  Longest length (3-24)                          24
    7  Knowledge (own, claude or both)                both
    8  Unique email style (no plain or decorated)     on
    9  Allow usernames the knowledge learned from     off
   10  Seed (0 = random each time)                    0
  Own knowledge
   11  File                                           usergen.model
  History
   12  Skip usernames given before                    on
   13  Same name with other digits counts as given    off
   14  File                                           usergen.history
  Saving
   15  Add to each saved username (none for nothing)  @hotmail.com
   16  Shuffle saved usernames                        on
    0  Back
```

- **Context length** is how many previous characters the model looks at.
  It is fixed when your own knowledge is created, so a change applies after
  Clear own knowledge.
- **Save rejected usernames** writes each garbage username skipped during
  training, with the reason, to `rejected_<count>.txt`.
- **Dry run** shows what training would learn without saving anything. While
  it is on, the menu says so next to Training.
- **Seed** makes Edit repeatable: the same seed, model and input
  always give the same output.

## Speed

Measured on a 4-core machine; more cores are faster.

| Task | Input | Time |
|------|-------|------|
| Training | 2,000,000 lines | 2.0 s |
| Edit, Claude knowledge | 1,000,000 email-style usernames → 20M | 11 s |
| Edit, Claude knowledge | 3,000,000 email-style usernames → 100M | 81 s |
| Checking edits against the history | 1,000,000 edits, history of 100 million | 0.3 s |
| Adding a list to the history | 100,000,000 usernames | 15 s |

Training checks and deduplicates names in file order, then counts patterns on
every core. Editing splits the input across every core and writes results in
input order. For a given seed and knowledge, the output is identical on
every run.

## How training learns

Training reads every username (an email address counts as the part before
the `@`), skips junk and names it learned before, and learns:

- **Letter patterns**: which letter follows each 3, so it can write names
  the way the list spells them.
- **Words**, and whether each starts names (`maria`) or comes later
  (`garcia`). Names that show their words (`maria.garcia`, `MariaGarcia`)
  teach them directly. Names that run them together (`mariagarcia92`) are
  split once the whole file is read, using the 7,400 names Claude knows
  and every word learned so far:
  - into two known words, the first one that starts names and the second
    one that comes later: `maria` + `garcia`, never `mariag` + `arcia`. A
    known name is never cut (`christina`, not `chris` + `tina`);
  - a new word after a known first name (`hollis` in `kevinhollis`), or
    before a known last name, once it comes next to two different ones,
    so one odd name teaches nothing. An initial and a known word
    (`efarrell`) is not a new word;
  - a word that makes up a whole name in three or more names (`dariwex`
    in `dariwex07`, `dariwex96`, `dariwex2004`).

  Each pass uses what the last learned, so `hollis`, once learned, splits
  `lucashollis` too.
- **Numbers** people put in names.
- **Shapes**: how often names are built each way, like `name.name12` or
  `namename1999`. 3 - Knowledge info lists the most common:

```
  Shapes       name.name 25%, namename 9%, name123 8%, name1234 8%, name 8%
```

## How it edits

Each username is split into words, numbers and separators
(`xXSniperXx` → `x` `X` `Sniper` `Xx`), then edited five ways:

| Edit | Example |
|------|---------|
| swap a word or number for one learned from other usernames | `maria.garcia92` → `kayla.garcia92` |
| keep the leading words and let the model write the rest | `kevin.hollis` → `kevin.lorenzo` |
| let the model add up to 4 characters to the end | `maria.garcia92` → `maria.garcia928` |
| drop a number | `samforest2004` → `samforest` |
| rebuild it in a shape the knowledge learned, as often as it saw each | `mariagarcia92` → `maria.garcia92`, `maria_garcia1994` |

When the model writes characters, it only continues from patterns it has
actually seen, and never guesses from less context. Every new word it writes
must be made of words it learned: a known word, several run together
(`juanbaker`), or one after an initial (`jsmith`). Fragments like `leepy`
are rejected. Every edit must pass the garbage
filter below. So a username unlike anything the model learned gets few or no
edits rather than junk; train on usernames in the same style as the ones you
edit.

Words are learned only from usernames that show where words start and end
(`ShadowWolf`, `shadow_wolf`), and letters split by a leetspeak digit
(`Fr0zen`) aren't taken for words. The model also learns where each word
goes: whether it starts names (`dark`, `john`) or comes later (`wolf`,
`smith`). Swaps put words only where they belong, so `john.smith` becomes
`john.washington` or `samir.smith`, never `john.priya` or `WolfFox`.
Wrappers like `xX…Xx`, `The` and `its` stay in place and are never swapped
in (with Unique email style on, they are taken off instead).

Only words the knowledge learned are swapped, each for one like it: a name
for a name, initials for initials (`yusuf.tk` → `yusuf.jb`). Words it doesn't
know, like the made-up `dariwex` in `dariwex07`, are kept, since they are what
make a name its own; the number changes instead (`dariwex96`).

Lowercase names that run words together are split where a learned word
ends (`tobiaslindqvist` → `tobias` `lindqvist`), so each part can be swapped
and the edit stays joined: `tobiasgentry`, `thanhlindqvist`. The first part
must be a word that starts names, so names the knowledge doesn't know, like
`warren`, are never cut into fragments. Numbers are swapped for numbers of
the same shape: a year for a year, two digits for two (`dariwex07` →
`dariwex96`).

The saved file has one username per line with no duplicates. It leaves out
the usernames you gave it and names any knowledge in use learned from. It is never
overwritten: if `edited_30.txt` exists, the next one is `edited_30_2.txt`.

## Garbage filtering

Garbage is never learned and never produced. A name is rejected if it:

| Rule | Rejected examples |
|------|-------------------|
| is outside 3–24 characters | `x`, `ThisIsAReallyLongUsernameThatNobodyUses` |
| has anything but letters, digits, `_`, `-`, `.` | `john@gmail.com`, `[deleted]`, `cool😎guy`, `has space` |
| is a placeholder or default account name | `deleted`, `AutoModerator`, `user_83921`, `Player7` |
| is less than half letters | `12345678`, `Johnny99887766` |
| looks like a hex ID | `8f3a9c2b1e` |
| contains a keyboard row or alphabet run of 5 | `asdfghjkl`, `qwerty123`, `abcdefg` |
| repeats a character 4+ times or a 2–3 character chunk 3+ times | `aaaaaa`, `NooooOob`, `hahaha`, `lolololol` |
| has 5 or more digits in a row | `xX_Sniper_12345` |
| has 7+ consonants in a row, or 6+ Latin letters with no vowel | `xkcdfjgh`, `x_k_c_d_f_g` |

Letters from any script are allowed, and real names such as `FirstStrike`,
`CyberPunk2077`, `L33tH4x0r`, `BananaSplit` and `xX_Reaper_Xx` pass.

## Commands

Everything the menu does is also a command, for scripts. Commands take
flags and ignore the menu's settings file, so scripts behave the same
wherever they run (they do use the history, `usergen.history`, unless
given `-no-history`). Progress bars are drawn only when output goes to a
terminal.

```sh
./usergen train names.txt more.txt          # own knowledge; or - for stdin
./usergen train -dry-run -show-rejected names.txt
./usergen edit mine.txt                     # both knowledges, 1 million usernames
./usergen edit -n 100M mine.txt             # 100 million usernames
./usergen edit -knowledge claude -n max mine.txt
./usergen edit -min 8 -max 12 -n 5000 -seed 42 mine.txt
./usergen edit -unique=false mine.txt       # any style, decorations kept
./usergen stats                             # your own knowledge
./usergen history import given.txt          # remember usernames given before
./usergen history stats
./usergen history clear -yes                # forget them all
```

| Flag | Command | Meaning |
|------|---------|---------|
| `-model` | all | your own knowledge's file (default `usergen.model`) |
| `-order` | train | characters of context for a **new** model (default 3) |
| `-show-rejected` | train | print each garbage username skipped and why |
| `-dry-run` | train | report what would be learned without saving |
| `-knowledge` | edit | `own`, `claude` or `both` (default `both`; without own knowledge, both uses Claude's) |
| `-n` | edit | how many usernames to make, like `100M`, `1.5M`, `250k`, or `max` (default `1M`) |
| `-min`, `-max` | edit | shortest and longest edit in characters (default 3-24) |
| `-seed` | edit | fixed seed for repeatable output (0 = random) |
| `-allow-known` | edit | allow names the knowledge learned from |
| `-unique` | edit | only lowercase email-style names, without decorations or plain names (default `true`) |
| `-history` | edit, history | the history's directory (default `usergen.history`) |
| `-no-history` | edit | don't skip or remember usernames given before |
| `-same-digits` | edit | a username with other digits counts as the same |
| `-suffix` | edit | added to each saved username (default `@hotmail.com`; `""` for nothing) |
| `-shuffle` | edit | save the usernames in random order (default `true`) |

## Own knowledge file

`usergen.model` is binary so millions of usernames save and load quickly. It
holds the character patterns, the learned words (with where they go in names)
and numbers, and a 64-bit fingerprint of every learned name (for skipping
duplicates), not the names themselves. Saves are atomic, so an interrupted
run never corrupts it.

Models from earlier versions still load. A `usergen.json` model is converted,
dropping any names the garbage filter rejects. A model saved before word
positions were recorded works without them until it's retrained: choose
5 - Clear own knowledge and train again to get position-aware swaps.

## Tests

```sh
go test ./...
go test ./edit -bench .
```
