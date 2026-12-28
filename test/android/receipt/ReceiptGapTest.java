package org.tailnetobserver.full;

public final class ReceiptGapTest {
    private static final long START = 20_000_000L;
    private static final long ACK = START - 12_000L;

    private static ReceiptGap.Sample sample(long dt, long active, long accepted, long last) {
        return new ReceiptGap.Sample(START + dt, 200_000 + dt, 100_000 + active, 7, accepted, last, true, true);
    }

    private static void require(boolean ok, String what) {
        if (!ok) throw new AssertionError(what);
    }

    private static ReceiptGap.Finding check(ReceiptGap.Sample first, ReceiptGap.Sample last) {
        ReceiptGap reader = new ReceiptGap();
        require(reader.observe(first) == null, "first sample alone");
        return reader.observe(last);
    }

    public static void main(String[] args) {
        ReceiptGap.Sample base = sample(0, 0, 4, ACK);
        ReceiptGap.Sample gap = sample(120_000, 5_000, 4, ACK);
        ReceiptGap.Finding note = check(base, gap);
        require(note != null && note.from == START && note.to == START + 120_000 &&
                note.sleep == 115_000 && note.previousReceipts == 4, "sleep evidence");
        require(note.fresh(note.asOf) && note.fresh(note.asOf + ReceiptGap.KEEP_MS - 1) &&
                !note.fresh(note.asOf - 1) && !note.fresh(note.asOf + ReceiptGap.KEEP_MS), "expiry");
        require(check(base, sample(120_000, 24_000, 5, START + 119_900)) != null, "one late receipt at 80 percent");
        require(check(base, sample(120_000, 24_001, 4, ACK)) == null, "below 80 percent");
        require(check(base, sample(90_000, 0, 4, ACK)) != null, "exact threshold");
        require(check(base, sample(89_999, 0, 4, ACK)) == null, "short wake");
        require(check(base, sample(120_000, 120_000, 4, ACK)) == null, "worker delay only");
        require(check(base, sample(120_000, 100, 5, START + 20_000)) == null, "receipt before gap");
        require(check(base, sample(120_000, 100, 6, START + 119_000)) == null, "multiple receipts");
        require(check(base, sample(120_000, 100, 5, START + 114_999)) == null, "uncertain timeline");
        require(check(base, sample(120_000, 100, 4, START + 119_000)) == null, "timestamp mismatch");
        require(check(base, sample(120_000, 100, 3, ACK)) == null, "counter reset");
        require(check(base, sample(21_600_001, 0, 4, ACK)) == null, "too long");
        require(check(sample(0, 0, 4, START - 45_001), sample(120_000, 100, 4, START - 45_001)) == null,
                "old receipt predates sleep");
        require(check(new ReceiptGap.Sample(START, 200_000, 100_000, 7, 4, ACK, false, true), gap) == null,
                "foreground before gap");
        require(check(new ReceiptGap.Sample(START, 200_000, 100_000, 7, 4, ACK, true, false), gap) == null,
                "delay already reported");

        for (ReceiptGap.Sample bad : new ReceiptGap.Sample[]{
                null, sample(125_000, 7_000, 0, 0),
                new ReceiptGap.Sample(START + 240_000, 440_000, 106_000, 8, 4, ACK, true, true),
                new ReceiptGap.Sample(START + 240_000, 440_000, 106_000, 0, 4, ACK, true, true),
                new ReceiptGap.Sample(START + 243_000, 440_000, 106_000, 7, 4, ACK, true, true),
                new ReceiptGap.Sample(START + 237_000, 440_000, 106_000, 7, 4, ACK, true, true),
                new ReceiptGap.Sample(START + 240_000, 440_000, 99_000, 7, 4, ACK, true, true),
                sample(240_000, 6_000, 5, START + 240_001),
                sample(240_000, 6_000, 5, ACK - 1)
        }) {
            ReceiptGap reader = new ReceiptGap();
            reader.observe(base);
            require(reader.observe(gap) != null, "expected prior evidence");
            require(reader.observe(bad) == null, "stale evidence survived invalidation");
        }

        ReceiptGap reader = new ReceiptGap();
        reader.observe(base);
        ReceiptGap.Finding previous = reader.observe(gap);
        require(previous == reader.observe(sample(123_000,8_000,5,START + 123_000)), "preserve across replay");
        require(reader.observe(sample(120_000 + ReceiptGap.KEEP_MS,5_000 + ReceiptGap.KEEP_MS,
                6,START + 120_000 + ReceiptGap.KEEP_MS)) == null, "expired history");
        reader.clear();
        require(reader.observe(gap) == null, "activation boundary");
        require(!ReceiptGap.stale(ACK, ACK + 89_999) && ReceiptGap.stale(ACK, ACK + 90_000)
                && ReceiptGap.stale(ACK, ACK - 1) && ReceiptGap.stale(0, START), "title freshness");
    }
}
