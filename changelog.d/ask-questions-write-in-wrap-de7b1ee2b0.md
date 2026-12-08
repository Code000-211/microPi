### Fixed

- AskQuestions TUI: wrap long questions, options, descriptions and write-in answers instead of truncating them with `...`; keep the write-in caret visible in a scrollable, capped viewport with grapheme-aware editing; move the caret between wrapped rows with Up/Down, preserving the display column and clamping on short rows. <!-- fix: de7b1ee2b0 -->
