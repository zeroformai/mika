export function initialize() {
  const close = document.getElementById("shortcut-help-close");
  if (close) close.addEventListener("click", closeShortcuts);
  const dialog = shortcutsDialog();
  if (dialog) {
    dialog.addEventListener("click", (event) => {
      if (event.target === dialog) closeShortcuts();
    });
  }
}

export function open() {
  applyPreferences();
  const dialog = shortcutsDialog();
  if (!dialog.open) dialog.showModal();
}
