package org.tailnetobserver.full;

/** Local R09 evidence, owned by the VPN service worker, never persisted. */
final class ReceiptGap {
    static final long KEEP_MS = 15 * 60_000L;
    private static final long MIN_MS = 90_000L;
    private static final long MAX_MS = 6 * 3_600_000L;

    static final class Sample {
        final long wall, elapsed, awake;
        final long run, receipts, last;
        final boolean background, reporting;

        Sample(long wall, long elapsed, long awake, long run, long receipts, long last,
               boolean background, boolean reporting) {
            this.wall = wall;
            this.elapsed = elapsed;
            this.awake = awake;
            this.run = run;
            this.receipts = receipts;
            this.last = last;
            this.background = background;
            this.reporting = reporting;
        }

        boolean valid() {
            return wall > 0 && elapsed >= 0 && awake >= 0 && awake <= elapsed &&
                    run > 0 && receipts > 0 && last > 0 && last <= wall;
        }
    }

    static final class Finding {
        final long from, to, sleep, asOf, previousReceipts;

        Finding(Sample a, Sample b, long sleep) {
            this.from = a.wall;
            this.to = b.wall;
            this.sleep = sleep;
            this.asOf = b.elapsed;
            this.previousReceipts = a.receipts;
        }

        boolean fresh(long elapsed) {
            return elapsed >= asOf && elapsed - asOf < KEEP_MS;
        }
    }

    private Sample previous;
    private Finding latest;

    void clear() {
        previous = null;
        latest = null;
    }

    // A stale acknowledgment alone says nothing about the network or sleep.
    static boolean stale(long last, long wall) {
        return last <= 0 || last > wall || wall - last >= MIN_MS;
    }

    Finding observe(Sample b) {
        if (b == null || !b.valid()) {
            clear();
            return null;
        }
        Sample a = previous;
        previous = b;
        if (a == null || a.run != b.run) {
            latest = null;
            return null;
        }

        long dt = b.elapsed - a.elapsed;
        long active = b.awake - a.awake;
        long wall = b.wall - a.wall;
        long accepted = b.receipts - a.receipts;
        // Do not infer across clock changes, process replacement, broken
        // samples, or a snapshot in which the receipt facts disagree.
        if (dt < 0 || dt > MAX_MS || active < 0 || active > dt + 50 ||
                wall < 0 || wall > MAX_MS + 2_000 || Math.abs(wall - dt) > 2_000 ||
                accepted < 0 || b.last < a.last || (accepted == 0 && b.last != a.last)) {
            clear();
            return null;
        }
        if (latest != null && !latest.fresh(b.elapsed)) latest = null;

        // A late local receipt can arrive between wake-up and this view.
        // Multiple arrivals cannot be located precisely from these samples.
        boolean singleLate = accepted == 1 && b.last - a.wall >= MIN_MS && b.wall - b.last <= 5_000;
        long sleep = dt - active;
        if (a.background && a.reporting && a.wall - a.last <= 45_000 &&
                sleep >= MIN_MS && sleep * 5 >= dt * 4 && wall >= MIN_MS &&
                (accepted == 0 || singleLate)) {
            latest = new Finding(a, b, sleep);
        }
        return latest;
    }
}
