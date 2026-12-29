# Wave 6 Android 14 E2E and R8 release smoke test

The live run used the `android_test` InstaBox VM with Redroid Android 14
(`x86_64`, `emulator-5554`) and a software-rendered guest GPU. `adb reverse`
forwarded ports `8080`, `8081`, `8082` and `9000` to the `jsr-qa-*` Docker
Compose stack. The four Go services (`core-api`, `gateway-ws`, `media-worker`
and `notify-worker`) ran with PostgreSQL 17, NATS JetStream, Valkey 9 and MinIO.

## Release artifacts

Both builds (`0830164` and `60105b0`) used R8 Full Mode. Standalone
`assembleRelease` enables `splits.abi` for the two split APKs. The
`arm64-v8a` APK measured 2.66 MB, leaving 73% headroom under the 10 MB budget.

`bundleRelease` disables `splits.abi` so the AAB can include `:voiceFeature`.
The whole universal AAB measured 6,505,330 B (6.51 MB). This provides a
conservative upper bound for the budget check. The per-ABI Play download
size was not measured.

| Artifact | Bytes | MiB | MB | Result |
| --- | ---: | ---: | ---: | --- |
| `androidApp-arm64-v8a-release-unsigned.apk` | 2,656,522 | 2.53 | 2.66 | PASS |
| `androidApp-x86_64-release-unsigned.apk` | 2,655,628 | 2.53 | 2.66 | PASS |
| `androidApp-release.aab` | 6,505,330 | 6.20 | 6.51 | PASS |

## R8 Full Mode launch

The release APK was signed with the local debug keystore and installed on
`emulator-5554`. The first launch crashed during
`androidx.startup.InitializationProvider` initialization with
`java.lang.NoSuchMethodException: androidx.work.impl.WorkDatabase_Impl.<init> []`.

[PR #38](https://github.com/jamshedpur-tech/jsr-app/pull/38) (`fix(T6.1b)`,
`0830164`) added targeted keep rules for `RoomDatabase`, `ListenableWorker`
and `androidx.startup.Initializer` in `mobile/androidApp/proguard-rules.pro`.

| After PR #38 | Observation | Result |
| --- | --- | --- |
| Cold start TTID, `am start -W`, `LaunchState: COLD` | `TotalTime: 372 ms`, `WaitTime: 374 ms` | PASS (< 450 ms) |
| Warm/hot start, `LaunchState: HOT` | `TotalTime: 40 ms`, `WaitTime: 41 ms` | PASS |
| Fatal Logcat, `AndroidRuntime:E` | 0 lines, 0 crashes | PASS |

## Compose UI instrumentation

`:androidApp:connectedDebugAndroidTest` passed **11/11** on `emulator-5554`
both before and after [PR #39](https://github.com/jamshedpur-tech/jsr-app/pull/39)
(`60105b0`). Both runs reported `failures=0, errors=0, skipped=0`.

Coverage included these tests.

- `reverseTimelineScrollsThroughOneThousandMessagesAndBack` exercised a 1,000-message reverse `LazyColumn` and Jump-to-latest.
- `tappingIntroFinishesOnceBeforeAnimationEnds`
- `emailToSixDigitOtpToValidatedProfile`
- `communitySwitchShowsUnreadAndMentionBadgesAndOpensChannel`
- `composerCapsPasteAtFourThousandWithoutSplittingEmoji`
- `optimisticSendReconcilesInPlace`
- `reactionAndReplyActionsTargetTheSelectedMessage`
- `discoveryOffersOnlyPublicCommunitiesForJoining`
- `memberDrawerGroupsPresenceAndReportsTheRightMember`
- `profileSavesOnlyChangedFields`
- `reportRequiresReasonAndSubmitsMessageDetails`

## Live full-stack protocol verification

Onboarding exposed a route mismatch. Mobile `JsrApiClient.updateProfile`
sent `PATCH /v1/me`, while `core-api` mounted `PATCH /v1/users/me`.
PR #38 (`0830164`) added the `PATCH /v1/me` alias and preserved the existing
`PATCH /v1/users/me` route. The following Protobuf + Zstd requests returned
**HTTP 200** through `adb reverse`.

| Request | Live verification |
| --- | --- |
| `POST /v1/auth/otp/request` | The UI rendered the `Dev OTP • 456063` pill. |
| `POST /v1/auth/google` | Dev quick sign-in succeeded. |
| `PATCH /v1/me` | Onboarding saved the profile. |
| `GET /v1/bootstrap` | Bootstrap succeeded. |
| `GET /v1/channels/*/history` | Channel history loaded. |
| `POST /v1/messages` | Android 14 sent “Live from Bistupur on Steel City OLED!” PostgreSQL persisted it, NATS and `gateway-ws` delivered it, and the UI showed emerald `✓✓`. |
| `GET /v1/communities/10/members` | Valkey presence appeared as `ONLINE — 1` with a cyan ring. |
| `GET /v1/communities/discover` | Community discovery succeeded. |

The live WebSocket showed `● Connected`, and `ProfileSettingsScreen` showed
`LIVE`. E2E capture covered all four combinations of 360 dp and 412 dp widths
with 1.0× and 1.3× font scales, with zero fatal exceptions (`fatal_logcat.txt`,
0 bytes). The [Round 1 visual audit](visual-audit-final.md) reviewed 18
curated screenshots and excluded Flagship at 1.3×.

## Before Play Store release

Run Macrobenchmark (`:benchmark`) GPU frame timing with the hardware
`dumpsys gfxinfo` pipeline and generate the Baseline Profile on a physical
ARM64 device. Redroid used a software guest GPU, so the scroll test establishes
functional coverage only.
