import "./helpers/dom.ts";
import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import React from "react";
const { render, screen, cleanup } = await import("@testing-library/react");
const { QRCodeSVG } = await import("@rc-component/qrcode");
const { default: OTPAuthQRCode } = await import("../src/components/mfa/OTPAuthQRCode.tsx");
const { colors } = await import("../src/theme/tokens.ts");
afterEach(cleanup);
test("OTP QR preserves the encoder settings and updates to the current enrollment URI", () => {
  const first = "otpauth://totp/gpuworks:ops?secret=JBSWY3DPEHPK3PXP";
  const second = "otpauth://totp/gpuworks:ops?secret=KRUGS4ZANFZSAYJA";
  const reference = render(<QRCodeSVG value={first} size={168} level="M" bgColor="transparent" fgColor={colors.text} />);
  const expected = reference.container.innerHTML;
  reference.unmount();
  const view = render(<OTPAuthQRCode value={first} label="Authenticator QR" />);
  assert.equal(screen.getByRole("img", { name: "Authenticator QR" }).innerHTML, expected);
  view.rerender(<OTPAuthQRCode value={second} label="New QR" />);
  const actual = screen.getByRole("img", { name: "New QR" }).innerHTML;
  assert.notEqual(actual, expected);
  view.unmount();
  const updated = render(<QRCodeSVG value={second} size={168} level="M" bgColor="transparent" fgColor={colors.text} />);
  assert.equal(actual, updated.container.innerHTML);
});
test("OTP QR keeps its label but draws no code before an enrollment URI exists", () => {
  render(<OTPAuthQRCode value="" label="Authenticator QR" />);
  assert.equal(screen.getByRole("img", { name: "Authenticator QR" }).querySelector("svg"), null);
});
