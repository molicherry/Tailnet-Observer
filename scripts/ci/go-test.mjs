// go test exits successfully when -run matches nothing. Require a positive
// pass event for each named test as well as a pass for its package.
import { strict as assert } from 'node:assert'
import { spawnSync } from 'node:child_process'
import { stripVTControlCharacters } from 'node:util'

export const suites = {
  relay: ['PrivateRelayOverLocalTailnet', 'LocalEnrollmentOverPrivateControl',
    'LocalEnrollmentOverPrivateControl/browser', 'LocalEnrollmentOverPrivateControl/fresh',
    'LocalEnrollmentOverPrivateControl/approval'],
  selector: ['ObserverPreferredRoutes', 'ObserverRejectUnstableRelay', 'ObserverDiscontinuityAndMinimumVotes',
    'ObserverRecoveryAndLease', 'ObserverManualAndAssist', 'ObserverAssistWithdrawalAndExpiry',
    'ObserverLossAndJitter', 'ObserverRelayReplacement', 'ObserverProgressTracksDecision',
    'ObserverProgressResetsAndModes', 'ObserverFailbackDoesNotMixReasons',
    'ObserverFailbackStartsFreshOnRecovery', 'ObserverFailbackAlternatingAndUnavailable'],
  localapi: ['ObserverFullProjection', 'ObserverNetworkNoExternalEndpointOrImpliedUDP',
    'ObserverPathLocalPermissions', 'ObserverDecisionReadOnly', 'ObserverRelayProjection'],
  transport: ['ObserverJournalTracksOnlyObservedSelections', 'ObserverJournalConcurrentReaders',
    'ObserverChallengeMustBeCurrentAndMutual', 'ObserverSameClockTickReply', 'ObserverDirectOrigin',
    'ObserverBatchOwnershipAndCongestion', 'ObserverRevokedSiteCannotRendezvous',
    'ObserverIdentityRotationDiscardsPendingAndActiveGrants', 'ObserverConcurrentRevokeAndNesting',
    'ObserverExistingHeartbeatOnly', 'ObserverAcceptedAttribution', 'ObserverRelayIdentityAndGeneration',
    'ObserverRelayFirstWriteIsBoundToOnePacket', 'ObserverRelayConcurrentSwitch',
    'ObserverPerPeerTrafficAttribution', 'ObserverInboundIndependentOfHasNetLog', 'ObserverDERPOnlyPeerActivePath',
    'ObserverPathChangeEvents', 'ObserverBoundedQueueNonBlockingUnderConcurrency'],
  path: ['ObserverPathManual', 'ObserverPathMultipleSites', 'ObserverPathSilentSite',
    'ObserverPathNoUsableImprovement', 'ObserverPathNoUsableImprovement/slower_site',
    'ObserverPathNoUsableImprovement/over_budget', 'ObserverPathAutomatic',
    'ObserverPathAutomatic/latency', 'ObserverPathAutomatic/loss', 'ObserverPathAutomatic/jitter'],
  runner: ['RunnerRecovery', 'TaskWhitelistAndTarget', 'CycleControlAndDeliveryFailures', 'CycleRollbackBeforeDelivery',
    'RunnerRejectsInvalidNameBeforeIO', 'ReopenPrivateTrial', 'RollbackRetryAfterWriteRefusal',
    'TrialInvalidReportAndCancellation', 'TrialReceiptsDetached', 'JournalReceiptConsistency',
    'TrialRollbackWriteFailure', ...['start', 'stop'].flatMap(action =>
      ['conflict', 'unverified', 'login', 'unavailable', 'earlier-clock', 'revision', 'expired']
        .map(cause => 'TrialRollbackWriteFailure/' + action + '/' + cause))],
  manager: ['HistoryLocalNoClobberAndManagerReopen', 'HistoryLocalRejectsUnsafeFiles',
    'HistoryLocalRejectsLinkAndCancellationAtPublish', 'HistoryNeverAdvancesTheManagerClock',
    'HistoryTrialMayOnlyBeArchivedAfterReconciliation',
    'HistoryTrialMayOnlyBeArchivedAfterReconciliation/rollback',
    'HistoryTrialMayOnlyBeArchivedAfterReconciliation/confirm', 'ManagerNeedsCurrentRelayCheck',
    ...['rolled_back', 'completed', 'failed', 'missing'].map(mode => 'ManagerNeedsCurrentRelayCheck/' + mode),
    'RelayCheckMustFollowApproval', 'StaleRelayCannotAuthorize',
    ...['draft', 'approve', 'deliver', 'apply', 'healthcheck'].map(mode => 'StaleRelayCannotAuthorize/' + mode)],
  dashboard: ['Browser', 'BrowserPreferences', 'BrowserLocalFull', 'BrowserHostCollector'],
  alertbrowser: ['BrowserAlerts'],
  alerts: ['AlertLifecycleAndWatch', 'AlertDirectionRequiresActualProof', 'AlertReplacementDoesNotReuseBaselineOrAcknowledgement',
    'AlertThresholdsAndLimit', 'AlertNotificationRejectsUntrustedConfiguration', 'AlertNotificationPinnedAndMinimal'],
  privatealerts: ['PrivateAlertDashboard', 'PrivateAlertHostCollection', 'PrivateAlertRevocation', 'AlertRelayMeterAndConsent',
    'PrivateDeliveryWindow', 'PrivateDeliveryGrant', 'PrivateDeliveryPermissions'],
  channel: ['TrustedRootAndVersionPolicy', 'ChannelEndToEnd'],
  linuxarchive: ['LinuxUpgradeArchive'],
  linuxupdate: ['LegacyCollectorInventory', 'AgentUnitRecoveryOrdering', 'UpdateBindsBothKitsAndTrust', 'UpgradeOnlyRetainsAfterLocalConfirmation',
    'UnconfirmedRecoveryAndInterruptions', 'UpgradeRejectsRebootOrClockDiscontinuityAndKeepsRecoveryBounded',
    'UpgradeDetectsEveryFailedStep', 'JournalRejectsAmbiguity', 'BoundAdvanceOnly'],
  mobile: ['ReceiverHintsAndAmbiguity', 'ReceiverLookupLimitsAndCancellation', 'DiscoveryCloseDrainsDetachedDial',
    'StaleReceiverChoiceNeverRegisters', 'RegistrationBackoffAndPermanentFailures', 'PreviousActiveOnlyExtendsNetworkWait',
    'MonitorWakeRespectsServerLimits', 'DiscoveryNoPriorDestinationOrImplicitScan', 'FullAndroidPrivateReceiver',
    'AndroidPresetRebindsWithoutChangingProfileOrPath'],
  background: ['BindingAndPublicStatusAreSeparate', 'CollectorNeverManagesThirdPartyServices',
    'SupervisorServerHoldAndBackoff', 'SupervisorCancellationDuringServerHold',
    'ControlDispatcherDuringColdStart', 'SupervisorBackoffRejectionAndDelivery', 'SupervisorCallbacksSerializedAndCancelled',
    'NoSamplingAfterFailedHealthOrCancelledStartup', 'SupervisorStartupWithoutNetworkAndLateApproval', 'OnlyClosedHealthVocabulary'],
  sqlite: ['SQLiteWALConcurrentWriteAndLongRead', 'SQLiteWALOnlineBackupVACUUMInto',
    'SQLiteWALBatchedRetentionVacuumCheckpoint', 'SQLiteDiskBudgetGuard'],
  capacity: ['ReceiverStorageLoad', 'OnlineHistoryIncludesWALAndRestoresReceipts',
    'OnlineHistoryFixedReadWhileWriterCommits', 'OnlineHistoryRejectsWrongProfileAndDamagedFiles',
    'DiskHealthFileSizeAndWALBacklog', 'DiskFullDoesNotAcknowledgeAndCanRetry',
    'DiskWriterLimitsSurviveConnectionChange', 'DiskConcurrentSnapshotAndIngest',
    'FrameExpiryBoundedAfterAbnormalIDJump', 'RelayExpiryBoundedIncludingCascade', 'RelayExpiryAtomicPreservesQuotas',
    'RelayUsageNeedsCurrentCheck', 'RelayUsageNeedsCurrentCheck/expired',
    'RelayUsageNeedsCurrentCheck/missing', 'RelayUsageNeedsCurrentCheck/ahead'],
  migrationlab: ['LinuxLockContention', 'LinuxSameDeviceInitialState', 'LinuxNewIdentityNeedsPrivateState',
    'LinuxPrivateBackupAndNoLinks', 'LinuxJournalRejectsPartialData', 'LinuxLocalSocketOwner',
    'LinuxBackupCorruptionBlocksCommit', 'LinuxRecoveryFromDurableRecord', 'LinuxUpdatePrivateInventory',
    'LinuxUpdateSeparateOperatorAndAtomicExchange', 'LinuxUpdateAgentUnitExchange', 'LinuxInterruptProcess',
    ...['masked', 'sealed', 'started', 'saved_awaiting-login', 'pinned', 'saved_awaiting-business-check',
      'saved_committing', 'enabled', 'saved_committed', 'restoring', 'saved_restored']
      .flatMap(p => ['false', 'true'].map(enabled => `LinuxInterruptProcess/${p}/startup=${enabled}`))],
  offline: ['FullOfflineBlockedTransportAndEviction', 'FullOfflineLoad', 'FullOfflineRecovery'],
  android: ['StandaloneReadback', 'StandaloneReadback/omit-lib/arm64-v8a/libobserver.so',
    'StandaloneReadback/duplicate-lib/arm64-v8a/libobserver.so', 'StandaloneReadback/mutate-lib/arm64-v8a/libobserver.so',
    'StandaloneReadback/add-lib/x86/libobserver.so', 'StandaloneReadback/add-classes2.dex',
    'StandaloneReadback/mutate-classes.dex', 'StandaloneReadback/mutate-AndroidManifest.xml',
    'StandaloneReadback/mutate-resources.arsc', 'StandaloneReadback/mutate-res/drawable/observer.xml',
    'StandaloneReadback/omit-assets/licenses.txt', 'StandaloneReadback/mutate-assets/licenses.txt',
    'StandaloneReadback/tail-classes.dex', 'StandaloneReadback/tail-res/drawable/vpn.xml'],
  envelope: ['ReadbackEnvelope'],
  msi: ['MSINativeSearch', 'MSINativeMaintenance', 'MSINativePlatform', 'OwnerNativeConditions', 'OwnerDatabaseReadback'],
  setup: ['SetupDialogResource', 'DiagnosticResource', 'MaintenanceViews', 'CloseOnlyVerifiedWindowPair',
    'DesktopHoldNoticeAndRetry', 'DesktopRetryRequiresExplicitChoice', 'DesktopPresenceKeepsWindowAndTraySeparate',
    'RecheckOldReleaseAfterLateReader', 'DesktopProcessSelection', 'DesktopProcessIdentityNotInferred', 'DesktopProcessReplacement',
    'NoImplicitServiceOwnership', 'IndependentDiagnosticsDoNotOfferOriginalRecovery', 'OwnershipTransactionOutcomes',
    'OwnershipEvidence', 'OwnershipBackupEvidence', 'OwnerPayloadAndDiagnostics'],
  recovery: ['WindowsMigrationInterrupt', 'WindowsMigrationFailureBoundaries', 'WinHandoffInterruptedProcess', 'WinTrialCLI'],
  telemetry: ['PassiveSmoke', 'PassiveSmoke/agent-full', 'PassiveSmoke/agent-embedded',
    'PassiveSmoke/agent-lite', 'RecoveryPipeline', 'FullFeedbackBudget'],
  rebind: ['ReceiverPairedWindows', 'ReceiverMoveGuards', 'ReceiverRebindAndRollback', 'ReceiverHostRoster'],
  servicepipe: ['WindowsBackgroundFeedLab'],
  heartbeat: ['BackgroundThreeIntervals'],
  windows: ['ReadFullCore', 'FullHistoryFilter', 'WindowsFullCLI', 'DesktopFullCannotRunDirectly',
    'BackgroundProfileBoundaries', 'BackgroundCrashReleasesOnlyOwnProfile', 'BackgroundReopensOnlyForLostCore',
    'BackgroundRestartAfterCommittedUpload', 'BackgroundFeedReadOnly', 'BackgroundFeedRejectsInvalidFrameAndLostOwner',
    'BackgroundRequiresCompatibleUnattendedCore', 'BackgroundEnrollmentHold',
    'DesktopApprovalThroughFirstSnapshot', 'DesktopPendingRestartAndExplicitRenewal', 'DesktopRetrySameApprovedApplication',
    'DesktopApprovalPollTemporary', 'DesktopApprovalTemporaryCannotHideRejection',
    'DesktopMonitorOnlyPairedFull', 'DesktopMonitorPipeLifecycle', 'DesktopEchoStatusHasPriority', 'DesktopEchoSelectedDuringApproval',
    'DesktopPairedEchoExclusions', 'DesktopEchoNegotiation', 'CollectorJoinAndPinnedReadback',
    'CollectorProfileIsolation', 'AttendedPage', 'AttendedPageDirectory', 'AttendedPagePreflight',
    'LiteAutoProtectsExistingProfile', 'LiteDPAPIAndWriterLock', 'DesktopReceiverRegistrationBarrier',
    'ReceiverPairedWindows', 'ReceiverMoveGuards', 'ReceiverRebindAndRollback', 'ReceiverHostRoster'],
  desktop: ['WindowsClientContracts', 'DriveCloseDuringConnect', 'DriveAcceptKeepsFailures',
    'TrayWindowLifecycle', 'TrayCloseWaitsForAppShutdown', 'WithoutTrayKeepsSecondLaunchReachable',
    'DesktopWakeDoesNotWaitForUI', 'DesktopWakeConcurrentStart', 'DesktopWakeLegacyAndObjectCollision',
    'ManagedProfileConsistency', 'LocalMachineLabel', 'DirectoryRectangle', 'DirectoryObservationLifetime',
    'DirectoryNavigationDoesNotConsumeActions', 'DirectoryConcurrentRefreshAndHide', 'DirectoryCloseWhileVisible',
    'DirectoryActivityMatchesVerifiedConnection', 'DeviceDirectoryNative',
    'DesktopPairedEchoConsent', 'DesktopPairedEchoFrameSeparation',
    'ExplicitBackgroundActions', 'BackgroundReadinessRequiresVerifiedCore', 'OfflineBackgroundControlsGrantNoDesktopControls', 'UpdateScopeAndNativeChoice',
    'UpdateNoImplicitNetworkOrCredentialStorage', 'UpdateShutdownWaitsForOutstandingTask', 'UpdateExclusiveStageAndLaunch',
    'DesktopSavePresetDoesNotChangeCore', 'PathPresetsBoundToCurrentUserAndScope'],
}

// A failed worker may not have reached the receiver at all. Report only
// fixed stage names from the lab's numeric counters, never raw Go output.
export function passiveStage({ Action, Package, Test, Output }) {
  if (Action !== 'output' || Package !== 'github.com/molicherry/Tailnet-Observer/test/phase3' ||
      typeof Test !== 'string' || !suites.telemetry.includes(Test.slice(4)) || !Test.startsWith('TestPassiveSmoke/') ||
      typeof Output !== 'string' || Output.length > 320) return
  const match = /^[ \t]*passive_test\.go:\d+: writer=0 connects=(\d+) errors=(\d+) (?:os|wsa)_timeout=(\d+) deadlines=(\d+) slow_connects=\d+ worst_ms=\d+ challenges=\d+ registrations=(\d+) uploads=(\d+)\r?\n?$/.exec(Output)
  if (!match) return
  const [attempts, errors, timeouts, deadlines, registrations, uploads] = match.slice(1).map(Number)
  if (![attempts, errors, timeouts, deadlines, registrations, uploads].every(Number.isSafeInteger) ||
      errors > attempts || timeouts > errors || deadlines > errors) return
  if (timeouts) return 'loopback system timeout'
  if (deadlines) return 'loopback deadline'
  if (errors) return 'loopback dial error'
  if (!attempts) return 'no dial recorded'
  if (!registrations) return 'registration not observed'
  if (!uploads) return 'upload not observed'
  return 'upload reached handler'
}

// Extract the first recognized failure from the isolated .test origin. Do
// not copy URLs, screenshots, locator descriptions or arbitrary test names.
function dashboardStage({ Action, Package, Output }) {
  if (Action !== 'output' || Package !== 'github.com/molicherry/Tailnet-Observer/web' ||
      typeof Output !== 'string' || Output.length > 512) return
  const line = stripVTControlCharacters(Output).trim()
  const navigation = /^Error: page\.goto: net::ERR_CONNECTION_(TIMED_OUT|REFUSED) at http:\/\/observer\.test:\d{1,5}\/(?:#collectors)?$/.exec(line)
  if (navigation) return navigation[1] === 'TIMED_OUT' ? 'browser navigation timeout' : 'browser connection refused'
  if (/^Error: expect\(locator\)\.[a-zA-Z]+\([^()]*\) failed$/.test(line)) return 'browser assertion failed'
  if (/^browser_test\.go:\d+: browser execution did not finish: context deadline exceeded$/.test(line)) return 'browser process deadline'
  if (/^Test timeout of \d+ms exceeded\.$/.test(line)) return 'browser test deadline'
}

export function failureSummary(suite, stdout) {
  const known = new Set(suites[suite].map(n => 'Test' + n))
  const failed = new Set()
  const stages = new Map()
  const fixture = new Map()
  for (const line of stdout.split(/\r?\n/)) {
    let event
    try { event = JSON.parse(line) } catch { continue }
    const name = event?.Test
    if (!known.has(name)) continue
    if (event.Action === 'fail') failed.add(name)
    if (['dashboard', 'alertbrowser'].includes(suite) && event.Action === 'output' &&
        event.Package === 'github.com/molicherry/Tailnet-Observer/web' && typeof event.Output === 'string' && event.Output.length < 128) {
      const result = /^browser_test\.go:\d+: browser fixture: (entry handler returned|entry handler reached|connection accepted without entry|no connection accepted)$/.exec(event.Output.trim())
      if (result) fixture.set(name, result[1])
    }
    if (stages.has(name)) continue
    const stage = suite === 'telemetry' ? passiveStage(event) : ['dashboard', 'alertbrowser'].includes(suite) ? dashboardStage(event) : undefined
    if (stage) stages.set(name, stage)
  }
  const notes = [...failed].filter(n => stages.has(n)).map(n =>
    n + ' ' + stages.get(n) + (fixture.has(n) ? ' (' + fixture.get(n) + ')' : ''))
  return [[...failed].join(', '), notes]
}

export function verifyTests(suite, output) {
  assert.ok(Object.hasOwn(suites, suite), 'Unknown Go suite')
  const wanted = suites[suite].map(n => 'Test' + n)
  const pending = new Set(wanted)
  const packages = new Set()
  let passed = 0
  for (const line of output.split(/\r?\n/)) {
    if (!line) continue
    const { Action: action, Package: pkg, Test: name } = JSON.parse(line)
    assert.ok(action !== 'fail' && action !== 'build-fail', 'Go test or build failure')
    if (action === 'skip' && wanted.includes(name)) throw Error('Skipped ' + name)
    if (action !== 'pass') continue
    assert.ok(pkg, 'Unidentified test package')
    packages.add(pkg)
    if (!name) passed++
    else if (wanted.includes(name)) assert.ok(pending.delete(name), 'Unexpected duplicate test: ' + name)
  }
  assert.ok(packages.size === 1 && passed === 1, 'Missing or ambiguous package outcome')
  assert.equal(pending.size, 0, 'Missing required passes: ' + [...pending].join(', '))
  return wanted.length
}

if (import.meta.main) {
  const [suite, ...args] = process.argv.slice(2)
  assert.ok(Object.hasOwn(suites, suite) && args.length > 0, 'Expected a suite and go test arguments')
  // This lab needs an isolated Linux mount namespace and a static test binary.
  // Decode its framed output here. The enclosing pipeline checks docker's exit separately.
  const lab = suite === 'migrationlab'
  if (lab) assert.deepEqual(args, ['--offline-container'])
  const command = lab ? ['tool', 'test2json', '-p', 'github.com/molicherry/Tailnet-Observer/cmd/observer-migrate']
    : ['test', '-json', '-race', '-count=1', '-mod=readonly', ...args]
  const result = spawnSync('go', command, {
    encoding: 'utf8', windowsHide: true, maxBuffer: 64 << 20, timeout: 900_000,
    stdio: [lab ? 'inherit' : 'ignore', 'pipe', 'pipe'],
  })
  try {
    const n = verifyTests(suite, result.stdout ?? '')
    assert.ok(!result.error && result.status === 0 && !result.signal, 'go test did not complete')
    console.log(suite, n, 'required tests passed')
  } catch (error) {
    // Do not copy raw JSON events or possibly sensitive test output into logs.
    const [failed, notes] = failureSummary(suite, result.stdout ?? '')
    console.error(suite, 'failed, exit', result.status, failed)
    for (const note of notes) console.error(note)
    console.error(error instanceof SyntaxError ? 'Invalid go test event stream' : error.message)
    process.exitCode = 1
  }
}
