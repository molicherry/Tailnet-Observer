// go test exits successfully when -run matches nothing. Require a positive
// pass event for each named test as well as a pass for its package.
import { strict as assert } from 'node:assert'
import { spawnSync } from 'node:child_process'

export const suites = {
  dashboard: ['Browser', 'BrowserPreferences', 'BrowserLocalFull', 'BrowserHostCollector'],
  sqlite: ['SQLiteWALConcurrentWriteAndLongRead', 'SQLiteWALOnlineBackupVACUUMInto',
    'SQLiteWALBatchedRetentionVacuumCheckpoint', 'SQLiteDiskBudgetGuard'],
  offline: ['FullOfflineBlockedTransportAndEviction', 'FullOfflineLoad', 'FullOfflineRecovery'],
  envelope: ['ReadbackEnvelope'],
  msi: ['MSINativeSearch', 'MSINativeMaintenance', 'MSINativePlatform', 'OwnerNativeConditions', 'OwnerDatabaseReadback'],
  setup: ['SetupDialogResource', 'DiagnosticResource', 'MaintenanceViews', 'CloseOnlyVerifiedWindowPair',
    'DesktopHoldNoticeAndRetry', 'DesktopRetryRequiresExplicitChoice', 'DesktopPresenceKeepsWindowAndTraySeparate',
    'RecheckOldReleaseAfterLateReader', 'DesktopProcessSelection', 'DesktopProcessIdentityNotInferred', 'DesktopProcessReplacement',
    'NoImplicitServiceOwnership', 'IndependentDiagnosticsDoNotOfferOriginalRecovery', 'OwnershipTransactionOutcomes',
    'OwnershipEvidence', 'OwnershipBackupEvidence', 'OwnerPayloadAndDiagnostics'],
  recovery: ['WindowsMigrationInterrupt', 'WindowsMigrationFailureBoundaries', 'WinHandoffInterruptedProcess', 'WinTrialCLI'],
  telemetry: ['PassiveSmoke', 'RecoveryPipeline'],
  rebind: ['ReceiverPairedWindows', 'ReceiverMoveGuards', 'ReceiverRebindAndRollback', 'ReceiverHostRoster'],
  windows: ['ReadFullCore', 'FullHistoryFilter', 'WindowsFullCLI', 'DesktopFullCannotRunDirectly',
    'DesktopMonitorOnlyPairedFull', 'DesktopMonitorPipeLifecycle', 'DesktopEchoStatusHasPriority',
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
    'DesktopPairedEchoConsent', 'DesktopPairedEchoFrameSeparation'],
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
  const command = ['test', '-json', '-race', '-count=1', '-mod=readonly', ...args]
  const result = spawnSync('go', command, {
    encoding: 'utf8', windowsHide: true, maxBuffer: 64 << 20, timeout: 900_000,
  })
  try {
    const n = verifyTests(suite, result.stdout ?? '')
    assert.ok(!result.error && result.status === 0 && !result.signal, 'go test did not complete')
    console.log(suite, n, 'required tests passed')
  } catch (error) {
    // Do not copy raw JSON events or possibly sensitive test output into logs.
    const failed = (result.stdout ?? '').split(/\r?\n/).flatMap(line => {
      try {
        const { Action, Test } = JSON.parse(line)
        return Action === 'fail' && /^Test\w+$/.test(Test) ? [Test] : []
      } catch { return [] }
    })
    console.error(suite, 'failed, exit', result.status, failed.join(', '))
    console.error(error instanceof SyntaxError ? 'Invalid go test event stream' : error.message)
    process.exitCode = 1
  }
}
