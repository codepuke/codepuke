// The complete JS inventory (design-system.md section 6): two custom
// elements that enhance markup already working without them, and the copy
// buttons they add to code blocks.

// 4g. Copy buttons: a "copy" chip on the top border of a code block (a
// plain block's scroll-box, or a whole code-tabs block, which copies its
// visible tab). The code's text goes to the clipboard; if the clipboard is
// missing or refuses, the code is selected and the chip names the keys to
// press. One status region, shared by every chip, announces the outcome.
const copyKeys = /Mac|iP/.test(navigator.platform) ? "Cmd+C" : "Ctrl+C";
let copyStatus;

function addCopyButton(host, findPre) {
  if (host.querySelector(":scope > .copy-code")) return;
  if (!copyStatus) {
    copyStatus = document.createElement("div");
    copyStatus.className = "visually-hidden";
    copyStatus.setAttribute("role", "status");
    document.body.append(copyStatus);
  }
  const button = document.createElement("button");
  button.type = "button";
  button.className = "copy-code";
  button.setAttribute("aria-label", "Copy code");
  button.textContent = "copy";
  let timer;
  const report = (label, message, ms) => {
    button.textContent = label;
    button.dataset.done = "";
    // Empty first, so the same message twice is announced twice.
    copyStatus.textContent = "";
    setTimeout(() => (copyStatus.textContent = message), 100);
    clearTimeout(timer);
    timer = setTimeout(() => {
      button.textContent = "copy";
      delete button.dataset.done;
      copyStatus.textContent = "";
    }, ms);
  };
  button.addEventListener("click", async () => {
    const pre = findPre();
    if (!pre) return;
    // Chroma's line numbers are not code, and without the final newline a
    // pasted command waits for Enter.
    const code = pre.cloneNode(true);
    for (const n of code.querySelectorAll(".ln, .lnt")) n.remove();
    try {
      await navigator.clipboard.writeText(code.textContent.replace(/\n$/, ""));
      report("copied", "Copied", 2000);
    } catch {
      getSelection().selectAllChildren(pre);
      report(copyKeys, `Press ${copyKeys}`, 5000);
    }
  });
  host.append(button);
}

// The stored language choice. With site data blocked even reading the
// localStorage property throws, so each access sits whole inside a try:
// the tabs then work without remembering.
function storedLang() {
  try {
    return localStorage.getItem("codepuke:lang");
  } catch {
    return null;
  }
}

function storeLang(lang) {
  try {
    localStorage.setItem("codepuke:lang", lang);
  } catch {
    // not remembered; nothing else depends on it
  }
}

// 4a. <code-tabs>: builds the tab row, toggles sections, and keeps every
// instance on the page in sync. Page context beats stored preference: a
// data-default attribute (baked in by the renderer for project docs) wins
// the initial state, and clicks on such pages are never persisted. When a
// switch changes block heights, the clicked block is scroll-anchored so the
// reader never loses their place. A block with one language stays as the
// server rendered it: its label row is the caption, and a lone tab would
// be a control that does nothing. The tabs follow the ARIA tabs pattern:
// tab and tabpanel roles tied by id, a roving tabindex, and arrow, Home
// and End keys that move and select.
let codeTabsCount = 0;

customElements.define("code-tabs", class extends HTMLElement {
  connectedCallback() {
    if (this.querySelector(":scope > .ct-tabs")) return;
    addCopyButton(this, () => this.querySelector(":scope > section:not([hidden]) pre"));
    const sections = [...this.querySelectorAll(":scope > section")];
    if (sections.length < 2) return;

    const prefix = `ct${++codeTabsCount}`;
    const nav = document.createElement("nav");
    nav.className = "ct-tabs";
    nav.setAttribute("role", "tablist");
    const tabs = sections.map((s) => {
      const lang = s.dataset.lang;
      const tab = document.createElement("button");
      tab.type = "button";
      tab.id = `${prefix}-${lang}-tab`;
      tab.setAttribute("role", "tab");
      tab.dataset.lang = lang;
      tab.textContent = s.querySelector(".ct-label")?.textContent ?? lang;
      s.id ||= `${prefix}-${lang}`;
      s.setAttribute("role", "tabpanel");
      s.setAttribute("aria-labelledby", tab.id);
      s.tabIndex = 0;
      tab.setAttribute("aria-controls", s.id);
      tab.addEventListener("click", () => this.select(lang));
      nav.append(tab);
      return tab;
    });
    nav.addEventListener("keydown", (e) => {
      const i = tabs.indexOf(document.activeElement);
      if (i < 0) return;
      const next = {
        ArrowRight: (i + 1) % tabs.length,
        ArrowLeft: (i - 1 + tabs.length) % tabs.length,
        Home: 0,
        End: tabs.length - 1,
      }[e.key];
      if (next === undefined) return;
      e.preventDefault();
      tabs[next].focus();
      this.select(tabs[next].dataset.lang);
    });
    this.prepend(nav);

    this.show = (lang) => {
      const active = sections.some((s) => s.dataset.lang === lang)
        ? lang
        : sections[0].dataset.lang;
      this.dataset.active = active;
      for (const s of sections) s.hidden = s.dataset.lang !== active;
      for (const tab of tabs) {
        const on = tab.dataset.lang === active;
        tab.setAttribute("aria-selected", String(on));
        tab.tabIndex = on ? 0 : -1;
      }
    };
    document.addEventListener("codepuke:lang", (e) => this.show(e.detail));
    this.show(this.dataset.default || storedLang());
  }

  // select switches every block on the page to lang, keeping this block
  // where it is on screen.
  select(lang) {
    if (!this.dataset.default) {
      storeLang(lang);
    }
    const top = this.getBoundingClientRect().top;
    document.dispatchEvent(new CustomEvent("codepuke:lang", { detail: lang }));
    window.scrollBy(0, this.getBoundingClientRect().top - top);
  }
});

// 4c. <scroll-box>: toggles data-overflow when a line actually overflows,
// so CSS can draw the chip and fade, and data-end once it is scrolled to
// the end, so the fade stops covering the last characters. It makes the
// overflowing child focusable so a keyboard can scroll it. Without JS,
// native scroll remains. A code block outside code-tabs gets its copy
// button here.
customElements.define("scroll-box", class extends HTMLElement {
  connectedCallback() {
    const child = this.firstElementChild;
    if (!child) return;
    if (child.matches("pre") && !this.closest("code-tabs")) {
      addCopyButton(this, () => child);
    }
    const atEnd = () => {
      const end = this.hasAttribute("data-overflow") &&
        Math.abs(child.scrollLeft) + child.clientWidth >= child.scrollWidth - 1;
      this.toggleAttribute("data-end", end);
    };
    const measure = () => {
      if (child.scrollWidth > child.clientWidth) {
        this.setAttribute("data-overflow", "");
        child.tabIndex = 0;
      } else {
        this.removeAttribute("data-overflow");
        child.removeAttribute("tabindex");
      }
      atEnd();
    };
    child.addEventListener("scroll", atEnd, { passive: true });
    this.resizeObserver = new ResizeObserver(measure);
    this.resizeObserver.observe(child);
    measure();
  }
  disconnectedCallback() {
    this.resizeObserver?.disconnect();
  }
});
