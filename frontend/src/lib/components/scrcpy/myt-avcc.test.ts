// @ts-nocheck
import { expect, test } from "bun:test";
import { annexBIsKeyframe, annexBNaluTypes, avccBytesToAnnexB, avccToAnnexB } from "./myt-avcc";

function bytes(...values: number[]): Uint8Array {
  return new Uint8Array(values);
}

// Build a minimal avcC record with the sample SPS/PPS from a MYT H.264 stream.
function sampleRecord(): Uint8Array {
  const sps = new Uint8Array([
    0x67, 0x42, 0xc0, 0x1f, 0x8d, 0x8d, 0x50, 0x28, 0x02, 0xd9, 0x35, 0x01, 0x01, 0x01, 0x40,
  ]);
  const pps = new Uint8Array([0x68, 0xce, 0x3c, 0x80]);
  return new Uint8Array([
    1, 0x42, 0xc0, 0x1f, 0xff, 0xe1,
    sps.length >> 8, sps.length & 0xff, ...sps,
    1, pps.length >> 8, pps.length & 0xff, ...pps,
  ]);
}

test("avcC converts to Annex-B SPS and PPS with start codes", () => {
  const annex = avccBytesToAnnexB(sampleRecord());
  expect(Array.from(annex.slice(0, 4))).toEqual([0, 0, 0, 1]);
  expect(annex[4]).toBe(0x67);
  expect(annex.length).toBe(4 + 15 + 4 + 4);
  expect(Array.from(annex.slice(19, 23))).toEqual([0, 0, 0, 1]);
  expect(annex[23]).toBe(0x68);
});

test("avccToAnnexB decodes base64 input", () => {
  const base64 = Buffer.from(sampleRecord()).toString("base64");
  const annex = avccToAnnexB(base64);
  expect(annex[4]).toBe(0x67);
  expect(annex[23]).toBe(0x68);
});

test("invalid avcC is rejected", () => {
  expect(() => avccBytesToAnnexB(bytes(0, 1, 2))).toThrow();
  expect(() => avccBytesToAnnexB(bytes(1, 0x42, 0xc0, 0x1f, 0xff, 0xe0))).toThrow();
});

test("NAL types and keyframe detection scan both start code forms", () => {
  const idr = bytes(0, 0, 0, 1, 0x67, 1, 2, 0, 0, 1, 0x68, 3, 0, 0, 0, 1, 0x65, 9);
  expect(annexBNaluTypes(idr)).toEqual([7, 8, 5]);
  expect(annexBIsKeyframe(idr)).toBe(true);
  const pframe = bytes(0, 0, 0, 1, 0x41, 1, 2);
  expect(annexBIsKeyframe(pframe)).toBe(false);
});
