import { QRCodeSVG } from "@rc-component/qrcode";
import { colors } from "../../theme/tokens";

/** The QR code of an otpauth:// address, using the existing SVG encoder. */
export default function OTPAuthQRCode({ value, label }: { value: string; label: string }) {
  return (
    <div role="img" aria-label={label} className="flex justify-center">
      {value && <QRCodeSVG value={value} size={168} level="M" bgColor="transparent" fgColor={colors.text} />}
    </div>
  );
}
