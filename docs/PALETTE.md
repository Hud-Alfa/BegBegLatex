# BegBegLatex palette: "Coffee & Beige"

Warm, low-glare, paper-like. Light theme = latte/beige paper, dark theme = espresso.
All text/background pairs meet WCAG AA (ratios measured, listed in parentheses).
No gradients, no glows; brown is the brand colour, status colours stay distinguishable from it.

## Light ("Latte")
| Token | Hex | Use |
|---|---|---|
| `--bg` | `#F6F0E8` | app background (beige) |
| `--surface` | `#FBF7F1` | panels, dialogs, PDF pane frame |
| `--surface-2` | `#EFE5D8` | toolbar, left rail, tabs strip |
| `--surface-hover` | `#E7DACA` | hovered rows/buttons |
| `--border` | `#DCCDBA` | dividers, inputs |
| `--text` | `#2B1D14` | primary text, espresso (14.4 on bg) |
| `--text-muted` | `#6B5444` | secondary text (5.7 on surface-2) |
| `--accent` | `#7A4A2A` | primary buttons (Recompile), links, active tab |
| `--accent-hover` | `#643B20` | |
| `--accent-text` | `#FFFFFF` | text on accent (7.4) |
| `--accent-subtle` | `#EAD9C6` | selected file, active toggle background |
| `--focus` | `#B9773F` | focus ring (caramel), 2px outline + 2px offset |
| `--success` | `#4A7335` | "up to date" pill (5.2) |
| `--warning` | `#8F5E12` | warnings (5.2) |
| `--error` | `#A63D2F` | errors (5.9) |
| `--info` | `#2F5F7F` | info, compiling pill |

Editor (CodeMirror): background `#FFFDF9`, gutter `#F4ECE1`, active line `#F7EEE3`, selection `#EBD8C2`, cursor `#2B1D14`, matching bracket `#E2C9AA`.
Syntax: command `#7A4A2A` (7.3), environment name `#9A5B1E` (5.3), math `#2F5F7F` (6.8), comment `#7D6858` italic (5.2), brace/punctuation `#6B5444`, argument text = `--text`.

## Dark ("Espresso")
| Token | Hex |
|---|---|
| `--bg` | `#1C1511` |
| `--surface` | `#241B16` |
| `--surface-2` | `#2E231C` |
| `--surface-hover` | `#3A2C23` |
| `--border` | `#463529` |
| `--text` | `#F1E6D8` (14.6) |
| `--text-muted` | `#BCA894` (6.7 on surface-2) |
| `--accent` | `#C98B57` (latte caramel) |
| `--accent-hover` | `#D9A06D` |
| `--accent-text` | `#1C1511` (6.3) |
| `--accent-subtle` | `#3A2A1F` |
| `--focus` | `#E0A872` |
| `--success` | `#9BBF7C` (8.2) |
| `--warning` | `#E3AE55` (8.4) |
| `--error` | `#E8836F` (6.4) |
| `--info` | `#8FBCD8` |

Editor: background `#1F1814`, gutter `#241B16`, active line `#2A201A`, selection `#4A3628`, cursor `#F1E6D8`.
Syntax: command `#D9A06D` (7.7), environment `#E3B57E`, math `#8FBCD8` (8.6), comment `#9C8876` italic (5.2), punctuation `#BCA894`.

PDF dark mode keeps its inversion filter but tints toward the espresso background (`invert(0.88) hue-rotate(180deg) sepia(0.15)`), so pages read as warm paper rather than cold grey.
