<script lang="ts">
  // A confirmation in the page, as a modal dialog element: the browser keeps
  // the focus inside it. Used before anything that deletes or cannot be
  // undone, so it is built to be hard to confirm by accident:
  //
  //   - it opens with the focus on Cancel, never on the confirming button
  //     (an Enter that opened it, or a second Enter, cancels);
  //   - Escape, or any other way the browser closes the dialog, is a cancel,
  //     also while a request is running (the request goes on; the dialog
  //     cannot get stuck open);
  //   - closing puts the focus back where it was.
  //
  // The element exists only while it is open.
  import type { Snippet } from 'svelte';

  let {
    open,
    title,
    confirmLabel = 'Confirm',
    danger = false,
    busy = false,
    error = null,
    onconfirm,
    oncancel,
    children,
  }: {
    open: boolean;
    title: string;
    confirmLabel?: string;
    danger?: boolean;
    busy?: boolean;
    error?: string | null;
    onconfirm: () => void;
    oncancel: () => void;
    children?: Snippet;
  } = $props();

  function modal(node: HTMLDialogElement) {
    const opener = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    let leaving = false;
    // Closed by the browser (Escape) rather than by the page: that is a cancel.
    const closed = () => {
      if (!leaving) oncancel();
    };
    node.addEventListener('close', closed);
    node.showModal();
    node.querySelector<HTMLElement>('[data-cancel]')?.focus();
    return {
      destroy() {
        leaving = true;
        node.removeEventListener('close', closed);
        if (node.open) node.close();
        if (opener?.isConnected) opener.focus();
      },
    };
  }
</script>

{#if open}
  <dialog class="adm-dialog" use:modal aria-labelledby="adm-confirm-title" data-testid="confirm-dialog">
    <h2 id="adm-confirm-title">{title}</h2>
    {@render children?.()}
    {#if error}<p class="adm-msg" data-kind="error" role="alert" data-testid="confirm-error">{error}</p>{/if}
    <div class="adm-actions">
      <button class="adm-btn" data-kind="plain" type="button" onclick={oncancel} data-cancel data-testid="confirm-no">Cancel</button>
      <button class="adm-btn" data-kind={danger ? 'danger' : undefined} type="button" disabled={busy} onclick={onconfirm} data-testid="confirm-yes">
        {busy ? 'Working…' : confirmLabel}
      </button>
    </div>
  </dialog>
{/if}
