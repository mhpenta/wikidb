(() => {
  const script = document.currentScript;
  if (script.hasAttribute("data-viewer")) {
    const root = document.documentElement;
    const key = "wikidb:theme:" + new URL(script.src).pathname;
    try {
      const theme = localStorage.getItem(key);
      if (theme === "light" || theme === "dark") root.dataset.theme = theme;
    } catch { /* Storage is optional. */ }
    document.addEventListener("DOMContentLoaded", () => {
      const theme = document.getElementById("viewer-theme");
      theme.value = root.dataset.theme || "system";
      theme.parentElement.hidden = false;
      theme.addEventListener("change", () => {
        root.dataset.theme = theme.value;
        try { localStorage.setItem(key, theme.value); } catch { /* Session only. */ }
      });
    });
  }

  document.addEventListener("DOMContentLoaded", () => {
    document.querySelectorAll("button.kb-copy").forEach(button => { button.hidden = false; });
  });

  function manualCopy(value) {
    const dialog = document.createElement("dialog");
    dialog.className = "kb-manual-copy";
    dialog.setAttribute("aria-label", "Manual copy");
    const label = document.createElement("label");
    const field = document.createElement("textarea");
    field.readOnly = true;
    field.spellcheck = false;
    field.value = value;
    label.append("Clipboard unavailable. Copy the selected text manually.", field);
    const done = document.createElement("button");
    done.textContent = "Done";
    done.addEventListener("click", () => dialog.close());
    dialog.addEventListener("close", () => dialog.remove());
    dialog.append(label, done);
    document.body.append(dialog);
    dialog.showModal();
    field.focus();
    field.select();
  }

  const timers = new WeakMap();
  document.addEventListener("click", async event => {
    const button = event.target.closest("button.kb-copy");
    if (!button) return;
    const value = button.querySelector("template")?.content.textContent
      ?? button.closest(".kb-code").querySelector("pre code").textContent;
    try {
      await navigator.clipboard.writeText(value);
    } catch {
      manualCopy(value);
      return;
    }
    const label = button.querySelector("span");
    const original = timers.get(button)?.original ?? label.textContent;
    clearTimeout(timers.get(button)?.timer);
    label.textContent = "Copied ✓";
    const timer = setTimeout(() => {
      label.textContent = original;
      timers.delete(button);
    }, 1800);
    timers.set(button, { original, timer });
  });
})();
