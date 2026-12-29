# Wave 6 Android 14 visual overflow audit

**Round 2 passed.** The three recaptured Compact screenshots showed no
remaining critical or major defects. The Round 1 blocker was the unread
pill covering the last message’s reactions.

## Scope and 10-point Steel City OLED rubric

E2E capture covered all four combinations of Compact (360×800 dp) and
Flagship (412×915 dp) at 1.0× and 1.3× font scales.

Round 1 covered all 10 app screens in 18 curated Android 14 screenshots.
The audit focused on Compact at 1.3× (worst case for large text on a small
screen) and Flagship at 1.0×. It also included one Compact 1.0× onboarding
screenshot and the R8 release smoke capture. The 18 images excluded
Flagship at 1.3×.

The checklist below reconstructs the rubric
from the project’s layout and color rules and the reported findings.

1. **Viewport fit.** Keep content within the screen width, including at 360 dp and 1.3× text.
2. **Text bounds.** Prevent clipped glyphs. Use `maxLines` and `TextOverflow.Ellipsis` for single-line labels.
3. **Wrapping.** Let longer text and chip rows wrap without pushing adjacent controls off screen.
4. **Overlap.** Keep messages, timestamps and reactions visible when the unread pill and typing indicator appear.
5. **System bars.** Keep prompts and actions clear of status and navigation bars.
6. **Keyboard and scrolling.** With the IME open, keep the focused field, composer and form actions reachable by scrolling.
7. **Touch targets.** Provide at least 48 dp for interactive targets, including the unread pill.
8. **Spacing.** Separate headings from chip rows and preserve clear gaps between the timeline, unread control and typing indicator.
9. **OLED surfaces and contrast.** Use CanvasBlack for the canvas, SurfaceObsidian for drawers, SurfaceSlate for cards and inputs, SurfaceHover for active pills and chips, and HairlineBorder for dividers. Check TextPrimary and TextSecondary for legibility on each surface.
10. **State colors.** Use MoltenAmber for active and unread cues, ElectricCyan for presence and live status, SuccessEmerald for success and DangerCoral for errors.

## Round 1

Three Codex `gpt-6.3-astra` vision auditors ran in parallel at `medium`
reasoning effort. The [Round 1 JSON](visual-audit-round1.json) records each
filename and finding.

| VM | Coverage | Screenshots | Critical | Major | Minor | Result |
| --- | --- | ---: | ---: | ---: | ---: | --- |
| `codex_wegoona` | Intro, auth, OTP, onboarding | 6 | 0 | 0 | 4 | PASS |
| `codex_binary` | Chat, unread, keyboard, drawer | 6 | 0 | 1 | 0 | FAIL |
| `codex_main` | Discover, profile, members | 6 | 0 | 0 | 0 | PASS |
| **Total** | **10 app screens** | **18** | **0** | **1** | **4** | |

## Remediation

`codex_wegoona` authored [PR #39](https://github.com/jamshedpur-tech/jsr-app/pull/39)
(`fix(T6.4)`, `60105b0`). Kiro Opus 5.5 cross-reviewed the changes.

- **VIS-005 · Major.** In `05_chat_unread_compact360_13x.png`, the amber
  “5 unread” pill covered the bottom message’s 🔥 1, 🚀 1 and 👍 1 reactions.
  In `ChatScreen.kt`, `JumpToBottomPill` moved out of the timeline overlay
  `Box` into a centered slot in the parent `Column` between the weighted
  timeline and `TypingIndicator`.
  It now has `8.dp` vertical spacing and a `48.dp` minimum touch target.
- **VIS-001 and VIS-002 · Minor.** In `IntroSplashScreen.kt`, “Tap to enter”
  changed from `TextMuted` to `TextSecondary` to improve contrast.
- **VIS-004 · Minor.** The first chip row sat only 2.5 dp below “Locality &
  role · Optional”. In `OnboardingProfileScreen.kt`, the `FlowRow` gained
  `Modifier.padding(top = Sm)`.

## Round 2

On `codex_binary`, Codex `gpt-6.3-astra` re-audited three recaptured
**360 dp at 1.3×** screenshots.

| Proof PNG | Focus |
| --- | --- |
| `final_01_intro_compact360_13x.png` | “Tap to enter” contrast |
| `final_04_onboard_compact360_13x.png` | Locality heading and chip spacing |
| `final_05_chat_unread_compact360_13x.png` | Unread pill and reaction visibility |

```json
{
  "overall_pass": true,
  "resolved_defects": ["VIS-001", "VIS-002", "VIS-004", "VIS-005"],
  "remaining_critical": 0,
  "remaining_major": 0,
  "remaining_defects": []
}
```

**VIS-003 · Minor** concerned onboarding scroll positioning with the IME open.
Round 2 reported no remaining defects but omitted VIS-003 from the resolved
list. The supplied results leave its individual disposition unspecified.

After PR #39, [Compose instrumentation](android-e2e-report.md) passed
**11/11** tests with `:androidApp:connectedDebugAndroidTest`.
