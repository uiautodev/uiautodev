// Helpers for converting the MYT server's AVCDecoderConfigurationRecord
// (sent as base64 avcC metadata) into the Annex-B SPS/PPS configuration packet
// that @yume-chan/scrcpy decoders consume.

function decodeBase64(value: string): Uint8Array {
  if (typeof atob === "function") {
    const binary = atob(value);
    const out = new Uint8Array(binary.length);
    for (let i = 0; i < binary.length; i++) out[i] = binary.charCodeAt(i);
    return out;
  }
  // Fallback for unusual runtimes without atob (the component always runs in
  // a browser/Bun where atob exists).
  const buffer = (globalThis as unknown as { Buffer?: { from(v: string, e: string): Uint8Array } }).Buffer;
  if (buffer) return new Uint8Array(buffer.from(value, "base64"));
  throw new Error("base64 decoding is not available");
}

const START_CODE = new Uint8Array([0, 0, 0, 1]);

function concat(parts: Uint8Array[]): Uint8Array {
  let total = 0;
  for (const part of parts) total += part.length;
  const out = new Uint8Array(total);
  let offset = 0;
  for (const part of parts) {
    out.set(part, offset);
    offset += part.length;
  }
  return out;
}

/** Convert AVCDecoderConfigurationRecord avcC bytes to Annex-B SPS/PPS. */
export function avccBytesToAnnexB(record: Uint8Array): Uint8Array {
  if (record.length < 7 || record[0] !== 1) {
    throw new Error("invalid avcC configuration record");
  }
  let offset = 5;
  const numSps = record[offset++] & 0x1f;
  if (numSps === 0) throw new Error("avcC has no SPS");
  const parts: Uint8Array[] = [];
  for (let i = 0; i < numSps; i++) {
    if (offset + 2 > record.length) throw new Error("truncated avcC SPS length");
    const length = (record[offset] << 8) | record[offset + 1];
    offset += 2;
    if (length === 0 || offset + length > record.length) throw new Error("truncated avcC SPS");
    parts.push(START_CODE, record.subarray(offset, offset + length));
    offset += length;
  }
  if (offset >= record.length) throw new Error("avcC has no PPS count");
  const numPps = record[offset++];
  if (numPps === 0) throw new Error("avcC has no PPS");
  for (let i = 0; i < numPps; i++) {
    if (offset + 2 > record.length) throw new Error("truncated avcC PPS length");
    const length = (record[offset] << 8) | record[offset + 1];
    offset += 2;
    if (length === 0 || offset + length > record.length) throw new Error("truncated avcC PPS");
    parts.push(START_CODE, record.subarray(offset, offset + length));
    offset += length;
  }
  return concat(parts);
}

/** Convert a base64 avcC metadata value into an Annex-B SPS/PPS packet. */
export function avccToAnnexB(base64: string): Uint8Array {
  return avccBytesToAnnexB(decodeBase64(base64));
}

/** Return NAL unit types found in an Annex-B byte stream. */
export function annexBNaluTypes(data: Uint8Array): number[] {
  const types: number[] = [];
  for (let i = 0; i + 3 < data.length; i++) {
    let start = -1;
    if (data[i] === 0 && data[i + 1] === 0 && data[i + 2] === 0 && data[i + 3] === 1) {
      start = i + 4;
    } else if (data[i] === 0 && data[i + 1] === 0 && data[i + 2] === 1) {
      start = i + 3;
    }
    if (start < 0 || start >= data.length) continue;
    types.push(data[start] & 0x1f);
    // Advance to the end of this start code so overlapping 00 00 01 patterns
    // inside the 4-byte form are not reported twice.
    i = start - 1;
  }
  return types;
}

/** Whether an Annex-B access unit contains an IDR slice (NAL type 5). */
export function annexBIsKeyframe(data: Uint8Array): boolean {
  return annexBNaluTypes(data).includes(5);
}
