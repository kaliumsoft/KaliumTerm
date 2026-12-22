// The color schemes of KyroTerm's settings, as in native_style.go:
// name, background, foreground, then the 16 program colors.
const palettes = [
  ["Default Dark", "17122b", "efe4fc", "343851 f24e50 008463 eca855 08639f c13282 2091f6 e2e3e8 8d91a5 ff7375 3ed7be fdc47d 6ba0c3 ff7dc5 44a7ff ffffff"],
  ["Default Light", "efe4fc", "17122b", "141729 f24e50 198c51 ab6918 004878 8f3c91 2091f6 eeeeee 3e4257 ff7375 21b568 fdc47d 1d6da2 ff7dc5 44a7ff ffffff"],
  ["Flexoki Dark", "100f0f", "cecdc3", "100f0f af3029 66800b ad8301 205ea6 a02f6f 24837b 878580 6f6e69 d14d41 879a39 d0a215 4385be ce5d97 3aa99f cecdc3"],
  ["Kanagawa Wave", "1f1f28", "dcd7ba", "16161d c34043 5d864d c0a36e 7e9cd8 6f549b 6a9589 c8c093 727169 e9585b 98bb6c e6c384 7fb4ca a18bc4 8bc5b9 dcd7ba"],
  ["Hacker Blue", "010515", "11b7ff", "1e2644 0d7eaf 529cbd 00608a 034765 648593 7ad6ff d1f1ff 2f385a 0fbdff 6fb7d3 43c3f4 5cc0e6 7ab2c7 4dceff fefefe"],
  ["Dracula", "282a36", "f8f8f2", "21222c ff5555 50fa7b f1fa8c bd93f9 ff79c6 8be9fd f8f8f2 6272a4 ff6e6e 69ff94 ffffa5 d6acff ff92df a4ffff ffffff"],
  ["Nord", "2e3440", "d8dee9", "3b4252 bf616a a3be8c ebcb8b 81a1c1 b48ead 88c0d0 e5e9f0 4c566a bf616a a3be8c ebcb8b 81a1c1 b48ead 8fbcbb eceff4"],
  ["One Dark", "282c34", "abb2bf", "282c34 e06c75 98c379 e5c07b 61afef c678dd 56b6c2 abb2bf 5c6370 e06c75 98c379 e5c07b 61afef c678dd 56b6c2 ffffff"],
  ["Tokyo Night", "1a1b26", "c0caf5", "15161e f7768e 9ece6a e0af68 7aa2f7 bb9af7 7dcfff a9b1d6 414868 f7768e 9ece6a e0af68 7aa2f7 bb9af7 7dcfff c0caf5"],
  ["Catppuccin Mocha", "1e1e2e", "cdd6f4", "45475a f38ba8 a6e3a1 f9e2af 89b4fa f5c2e7 94e2d5 bac2de 585b70 f38ba8 a6e3a1 f9e2af 89b4fa f5c2e7 94e2d5 a6adc8"],
  ["Gruvbox Dark", "282828", "ebdbb2", "282828 cc241d 98971a d79921 458588 b16286 689d6a a89984 928374 fb4934 b8bb26 fabd2f 83a598 d3869b 8ec07c ebdbb2"],
  ["Monokai", "272822", "f8f8f2", "272822 f92672 a6e22e f4bf75 66d9ef ae81ff a1efe4 f8f8f2 75715e f92672 a6e22e f4bf75 66d9ef ae81ff a1efe4 f9f8f5"],
  ["Solarized Dark", "002b36", "839496", "073642 dc322f 859900 b58900 268bd2 d33682 2aa198 eee8d5 002b36 cb4b16 586e75 657b83 839496 6c71c4 93a1a1 fdf6e3"],
  ["Solarized Light", "fdf6e3", "657b83", "073642 dc322f 859900 b58900 268bd2 d33682 2aa198 eee8d5 002b36 cb4b16 586e75 657b83 839496 6c71c4 93a1a1 fdf6e3"],
  ["CRT Green", "041309", "77ff94", "12361e 88ef95 54dc72 b1ffa0 41ba69 74d888 75f5aa 94fca4 398853 a4ffab 74ff87 d7ffc1 6be69c 96f8ad 9dffcd e2ffe6"],
  ["CRT DOS", "0000aa", "aaaaaa", "000000 aa0000 00aa00 aa5500 0000aa aa00aa 00aaaa aaaaaa 555555 ff5555 55ff55 ffff55 5555ff ff55ff 55ffff ffffff"],
  ["CRT Amber", "190e03", "ffbc55", "462706 ff9442 eead45 ffce65 d38e39 ed994f ffb970 ffc578 a86b28 ffb668 ffc35b ffe092 ffad53 ffc181 ffd696 fff0c0"],
];

const root = document.documentElement;
const preview = document.querySelector(".theme-preview");
const label = document.getElementById("theme-name");
const group = document.getElementById("swatches");

function apply([name, bg, fg, ansi]) {
  const c = ansi.split(" ");
  preview.style.setProperty("--t-bg", "#" + bg);
  preview.style.setProperty("--t-fg", "#" + fg);
  preview.style.setProperty("--t-c2", "#" + c[2]);
  preview.style.setProperty("--t-c3", "#" + c[3]);
  preview.style.setProperty("--t-c4", "#" + c[4]);
  preview.style.setProperty("--t-c6", "#" + c[6]);
  label.textContent = name;
  for (const b of group.children) {
    const on = b.dataset.name === name;
    b.setAttribute("aria-checked", String(on));
    b.tabIndex = on ? 0 : -1;
  }
}

for (const p of palettes) {
  const [name, bg, fg, ansi] = p;
  const c = ansi.split(" ");
  const b = document.createElement("button");
  b.type = "button";
  b.className = "swatch";
  b.setAttribute("role", "radio");
  b.dataset.name = name;
  const chip = document.createElement("span");
  chip.className = "chip";
  chip.style.background = "#" + bg;
  chip.setAttribute("aria-hidden", "true");
  for (const hex of [fg, c[1], c[2], c[3], c[4], c[5]]) {
    const i = document.createElement("i");
    i.style.background = "#" + hex;
    chip.append(i);
  }
  b.append(chip, name);
  b.addEventListener("click", () => apply(p));
  group.append(b);
}

// Arrow keys move between schemes, as in a radio group.
group.addEventListener("keydown", (e) => {
  if (e.altKey || e.ctrlKey || e.metaKey || e.shiftKey) return;
  const buttons = [...group.children];
  const i = buttons.indexOf(document.activeElement);
  const n = buttons.length;
  const target = {
    ArrowRight: (i + 1) % n, ArrowDown: (i + 1) % n,
    ArrowLeft: (i - 1 + n) % n, ArrowUp: (i - 1 + n) % n,
    Home: 0, End: n - 1,
  }[e.key];
  if (target === undefined) return;
  e.preventDefault();
  const next = buttons[target];
  next.focus();
  next.click();
});

// Start the preview on the scheme that matches the page theme.
apply(palettes[document.documentElement.dataset.theme === "light" ? 1 : 0]);

// Page theme: the saved choice, else the system's (set in <head> before paint).
const toggle = document.getElementById("theme-toggle");
toggle.hidden = false;
const meta = document.querySelector('meta[name="theme-color"]');
const systemLight = matchMedia("(prefers-color-scheme: light)");

function setTheme(theme) {
  root.dataset.theme = theme;
  const light = theme === "light";
  toggle.textContent = light ? "Dark mode" : "Light mode";
  meta.content = getComputedStyle(root).getPropertyValue("--hero-bg").trim();
}

toggle.addEventListener("click", () => {
  const next = root.dataset.theme === "light" ? "dark" : "light";
  try { localStorage.setItem("theme", next); } catch (e) {}
  setTheme(next);
});
systemLight.addEventListener("change", (e) => {
  let saved = null;
  try { saved = localStorage.getItem("theme"); } catch (err) {}
  if (!saved) setTheme(e.matches ? "light" : "dark");
});
setTheme(root.dataset.theme === "light" ? "light" : "dark");

// Screenshot tabs (WAI-ARIA tabs: arrows, Home and End move and select).
const tabs = [...document.querySelectorAll('.shots-tabs [role="tab"]')];

function selectTab(tab) {
  for (const t of tabs) {
    const on = t === tab;
    t.setAttribute("aria-selected", String(on));
    t.tabIndex = on ? 0 : -1;
    document.getElementById(t.getAttribute("aria-controls")).hidden = !on;
  }
}

for (const t of tabs) t.addEventListener("click", () => selectTab(t));
tabs[0].parentElement.addEventListener("keydown", (e) => {
  if (e.altKey || e.ctrlKey || e.metaKey || e.shiftKey) return;
  const i = tabs.indexOf(document.activeElement);
  const n = tabs.length;
  const target = { ArrowRight: (i + 1) % n, ArrowLeft: (i - 1 + n) % n, Home: 0, End: n - 1 }[e.key];
  if (target === undefined) return;
  e.preventDefault();
  tabs[target].focus();
  selectTab(tabs[target]);
});
