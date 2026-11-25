<script lang="ts">
  // A QR code as SVG elements (no image, no inline style, no script: the
  // strict CSP stays as it is). Always dark on white, whatever the theme:
  // scanners expect that.
  import { qrMatrix, qrPath } from './otpauth';

  let { text, label }: { text: string; label: string } = $props();

  const matrix = $derived(qrMatrix(text));
  const size = $derived(matrix.length);
</script>

<svg
  class="qr"
  viewBox="0 0 {size} {size}"
  role="img"
  aria-label={label}
  shape-rendering="crispEdges"
  data-testid="totp-qr"
  data-modules={size}
>
  <rect width={size} height={size} fill="#ffffff" />
  <path d={qrPath(matrix)} fill="#000000" />
</svg>

<style>
  .qr {
    display: block;
    width: min(100%, 15rem);
    height: auto;
    border: 1px solid var(--rule);
  }
</style>
