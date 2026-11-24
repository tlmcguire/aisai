/**
 * Editor and accessibility preferences.
 *
 * They are kept apart from the layout (state/ui.ts) because they are applied
 * differently: each one becomes a data attribute or a CSS variable on <html>,
 * and the stylesheets do the rest (see "accessibility" and "editor themes" in
 * styles/app.css). Nothing here needs the backend. Remembered in localStorage.
 */

import { create } from 'zustand';

/* ---------------- editor themes ---------------- */

/** The colours an editor theme sets; each becomes a --code-* variable. */
export interface CodePalette {
  bg: string;
  fg: string;
  gutter: string;
  keyword: string;
  string: string;
  number: string;
  comment: string;
  function: string;
  type: string;
  operator: string;
  property: string;
  variable: string;
  constant: string;
  decorator: string;
  regex: string;
  escape: string;
  tag: string;
  attribute: string;
  heading: string;
  link: string;
  diffAdd: string;
  diffRemove: string;
}

export interface EditorTheme {
  id: string;
  label: string;
  /** Whether the theme is dark (for the caret, selection and scrollbars). */
  dark: boolean;
  palette: CodePalette;
}

/**
 * The editor themes. "Match the app" follows the light or dark interface;
 * the others are fixed. The well-known palettes are published under the MIT
 * licence by their authors (One Dark: atom/one-dark-syntax, Dracula:
 * draculatheme.com, Nord: nordtheme.com, Solarized: ethanschoonover.com/solarized,
 * GitHub: primer/github-vscode-theme); only their colours are used here.
 */
export const EDITOR_THEMES: EditorTheme[] = [
  {
    id: 'verdigris',
    label: 'Verdigris (dark)',
    dark: true,
    palette: { bg: '#0a1112', fg: '#dde8e3', gutter: '#6f8a85', keyword: '#c792ea', string: '#c3e88d', number: '#f78c6c', comment: '#6b8a88', function: '#82aaff', type: '#ffcb6b', operator: '#89ddff', property: '#b2ccd6', variable: '#9fd3d0', constant: '#f78c6c', decorator: '#c792ea', regex: '#c3e88d', escape: '#f78c6c', tag: '#82aaff', attribute: '#ffcb6b', heading: '#ffcb6b', link: '#89ddff', diffAdd: '#c3e88d', diffRemove: '#f78c6c' },
  },
  {
    id: 'verdigris-light',
    label: 'Verdigris (light)',
    dark: false,
    palette: { bg: '#fbfcfb', fg: '#16201f', gutter: '#5a6b67', keyword: '#8a1c7c', string: '#2f6410', number: '#a14a00', comment: '#5f716d', function: '#1a4fb5', type: '#7a4b00', operator: '#0b5d73', property: '#35474a', variable: '#2a5d5a', constant: '#a14a00', decorator: '#8a1c7c', regex: '#2f6410', escape: '#a14a00', tag: '#1a4fb5', attribute: '#7a4b00', heading: '#7a4b00', link: '#0b5d73', diffAdd: '#2f6410', diffRemove: '#a14a00' },
  },
  {
    id: 'one-dark',
    label: 'One Dark',
    dark: true,
    palette: { bg: '#282c34', fg: '#abb2bf', gutter: '#8d97b0', keyword: '#c678dd', string: '#98c379', number: '#d19a66', comment: '#8f95a0', function: '#61afef', type: '#e5c07b', operator: '#56b6c2', property: '#e5707a', variable: '#98c379', constant: '#d19a66', decorator: '#c678dd', regex: '#98c379', escape: '#d19a66', tag: '#61afef', attribute: '#e5c07b', heading: '#e5c07b', link: '#56b6c2', diffAdd: '#98c379', diffRemove: '#e5707a' },
  },
  {
    id: 'dracula',
    label: 'Dracula',
    dark: true,
    palette: { bg: '#282a36', fg: '#f8f8f2', gutter: '#8b95bd', keyword: '#ff79c6', string: '#f1fa8c', number: '#bd93f9', comment: '#8b95bd', function: '#50fa7b', type: '#8be9fd', operator: '#ff79c6', property: '#66d9ef', variable: '#f1fa8c', constant: '#bd93f9', decorator: '#ff79c6', regex: '#f1fa8c', escape: '#bd93f9', tag: '#50fa7b', attribute: '#8be9fd', heading: '#8be9fd', link: '#66d9ef', diffAdd: '#50fa7b', diffRemove: '#ff79c6' },
  },
  {
    id: 'nord',
    label: 'Nord',
    dark: true,
    palette: { bg: '#2e3440', fg: '#d8dee9', gutter: '#95a0b3', keyword: '#81a1c1', string: '#a3be8c', number: '#c298c2', comment: '#95a0b3', function: '#88c0d0', type: '#8fbcbb', operator: '#81a1c1', property: '#d8dee9', variable: '#a3be8c', constant: '#c298c2', decorator: '#81a1c1', regex: '#a3be8c', escape: '#c298c2', tag: '#88c0d0', attribute: '#8fbcbb', heading: '#8fbcbb', link: '#88c0d0', diffAdd: '#a3be8c', diffRemove: '#81a1c1' },
  },
  {
    id: 'solarized-dark',
    label: 'Solarized Dark',
    dark: true,
    palette: { bg: '#002b36', fg: '#93a1a1', gutter: '#839496', keyword: '#859900', string: '#2aa198', number: '#ff86d5', comment: '#839496', function: '#78c8f5', type: '#b58900', operator: '#93a1a1', property: '#839496', variable: '#2aa198', constant: '#ff86d5', decorator: '#859900', regex: '#2aa198', escape: '#ff86d5', tag: '#78c8f5', attribute: '#b58900', heading: '#b58900', link: '#839496', diffAdd: '#2aa198', diffRemove: '#ff86d5' },
  },
  {
    id: 'solarized-light',
    label: 'Solarized Light',
    dark: false,
    palette: { bg: '#fdf6e3', fg: '#586e75', gutter: '#5a6b72', keyword: '#5f6c00', string: '#007a70', number: '#b02070', comment: '#5a6b72', function: '#006ec2', type: '#7c5a00', operator: '#586e75', property: '#5a6b72', variable: '#007a70', constant: '#b02070', decorator: '#5f6c00', regex: '#007a70', escape: '#b02070', tag: '#006ec2', attribute: '#7c5a00', heading: '#7c5a00', link: '#5a6b72', diffAdd: '#007a70', diffRemove: '#b02070' },
  },
  {
    id: 'github-light',
    label: 'GitHub Light',
    dark: false,
    palette: { bg: '#ffffff', fg: '#1f2328', gutter: '#6e7781', keyword: '#cf222e', string: '#0a3069', number: '#0550ae', comment: '#6e7781', function: '#8250df', type: '#953800', operator: '#1f2328', property: '#0550ae', variable: '#0a3069', constant: '#0550ae', decorator: '#cf222e', regex: '#0a3069', escape: '#0550ae', tag: '#8250df', attribute: '#953800', heading: '#953800', link: '#0550ae', diffAdd: '#0a3069', diffRemove: '#cf222e' },
  },
  {
    id: 'contrast-dark',
    label: 'High contrast (dark)',
    dark: true,
    palette: { bg: '#000000', fg: '#ffffff', gutter: '#d0d0d0', keyword: '#ff9eff', string: '#a8ff60', number: '#ffd866', comment: '#c0c0c0', function: '#78dce8', type: '#ffb86c', operator: '#ffffff', property: '#e0e0ff', variable: '#a8ff60', constant: '#ffd866', decorator: '#ff9eff', regex: '#a8ff60', escape: '#ffd866', tag: '#78dce8', attribute: '#ffb86c', heading: '#ffb86c', link: '#e0e0ff', diffAdd: '#a8ff60', diffRemove: '#ff9eff' },
  },
  {
    id: 'contrast-light',
    label: 'High contrast (light)',
    dark: false,
    palette: { bg: '#ffffff', fg: '#000000', gutter: '#333333', keyword: '#7a0070', string: '#0a4d00', number: '#7a3a00', comment: '#3d3d3d', function: '#00308f', type: '#5c3b00', operator: '#000000', property: '#202060', variable: '#0a4d00', constant: '#7a3a00', decorator: '#7a0070', regex: '#0a4d00', escape: '#7a3a00', tag: '#00308f', attribute: '#5c3b00', heading: '#5c3b00', link: '#202060', diffAdd: '#0a4d00', diffRemove: '#7a0070' },
  },
];

/** "Match the app": Verdigris in the matching brightness. */
export const MATCH_APP = 'app';

/* ---------------- preferences ---------------- */

export interface Prefs {
  /** An EDITOR_THEMES id, or MATCH_APP. */
  editorTheme: string;
  /** The editor's font size in pixels. */
  editorFontSize: number;
  /** Extra space between lines of code. */
  editorLineSpacing: 'compact' | 'normal' | 'relaxed';
  /** The minimap over the right edge of the editor. */
  minimap: boolean;
  /** Automatically insert matching closing brackets and quotes while typing. */
  autoClosePairs: boolean;
  /** W17: automatically run advisory check when opening a local project (default off). */
  autoCheckLocalDeps: boolean;
  /** Animations: follow the system setting, keep them few, or keep them all. */
  motion: 'system' | 'reduce' | 'full';
  /** Stronger borders and text, for low vision or bright rooms. */
  highContrast: boolean;
  /** A thick focus ring on every control, not only after keyboard use. */
  strongFocus: boolean;
  /** Underline links and link-like buttons. */
  underlineLinks: boolean;
  /** Severity colours that stay distinct with red-green colour blindness. */
  colourBlindSeverity: boolean;
  /** Wider letter, word and line spacing in prose (helps some dyslexic readers). */
  readableSpacing: boolean;
  /** A blinking caret in the editor and terminal. */
  cursorBlink: boolean;
}

export const DEFAULT_PREFS: Prefs = {
  editorTheme: MATCH_APP,
  editorFontSize: 13,
  editorLineSpacing: 'normal',
  minimap: true,
  autoClosePairs: true,
  autoCheckLocalDeps: false,
  motion: 'system',
  highContrast: false,
  strongFocus: false,
  underlineLinks: false,
  colourBlindSeverity: false,
  readableSpacing: false,
  cursorBlink: true,
};

const STORAGE_KEY = 'aisai.prefs.v1';

function load(): Prefs {
  try {
    const raw = localStorage.getItem(STORAGE_KEY);
    const saved = raw ? (JSON.parse(raw) as Partial<Prefs>) : {};
    const prefs = { ...DEFAULT_PREFS, ...saved };
    prefs.editorFontSize = Math.max(10, Math.min(24, Number(prefs.editorFontSize) || DEFAULT_PREFS.editorFontSize));
    if (prefs.editorTheme !== MATCH_APP && !EDITOR_THEMES.some((t) => t.id === prefs.editorTheme)) prefs.editorTheme = MATCH_APP;
    return prefs;
  } catch {
    return { ...DEFAULT_PREFS };
  }
}

export interface PrefsState extends Prefs {
  setPref: <K extends keyof Prefs>(key: K, value: Prefs[K]) => void;
  resetAccessibility: () => void;
}

export const usePrefsStore = create<PrefsState>((set) => ({
  ...load(),
  setPref: (key, value) => set({ [key]: value } as Partial<PrefsState>),
  resetAccessibility: () =>
    set({
      motion: DEFAULT_PREFS.motion,
      highContrast: DEFAULT_PREFS.highContrast,
      strongFocus: DEFAULT_PREFS.strongFocus,
      underlineLinks: DEFAULT_PREFS.underlineLinks,
      colourBlindSeverity: DEFAULT_PREFS.colourBlindSeverity,
      readableSpacing: DEFAULT_PREFS.readableSpacing,
      cursorBlink: DEFAULT_PREFS.cursorBlink,
      editorFontSize: DEFAULT_PREFS.editorFontSize,
      editorLineSpacing: DEFAULT_PREFS.editorLineSpacing,
    }),
}));

/** The theme the editor shows now, resolving "Match the app". */
export function resolvedEditorTheme(prefs: Pick<Prefs, 'editorTheme' | 'highContrast'>, appIsLight: boolean): EditorTheme {
  if (prefs.editorTheme === MATCH_APP) {
    const id = prefs.highContrast ? (appIsLight ? 'contrast-light' : 'contrast-dark') : appIsLight ? 'verdigris-light' : 'verdigris';
    return EDITOR_THEMES.find((t) => t.id === id) ?? EDITOR_THEMES[0];
  }
  return EDITOR_THEMES.find((t) => t.id === prefs.editorTheme) ?? EDITOR_THEMES[0];
}

/** Whether animations should be kept to a minimum now. */
export function motionReduced(prefs: Pick<Prefs, 'motion'> = usePrefsStore.getState()): boolean {
  if (prefs.motion === 'reduce') return true;
  if (prefs.motion === 'full') return false;
  try {
    return window.matchMedia('(prefers-reduced-motion: reduce)').matches;
  } catch {
    return false;
  }
}

const LINE_HEIGHT = { compact: 1.35, normal: 1.55, relaxed: 1.85 } as const;

/** Puts the preferences on <html>, where the stylesheets read them. */
export function applyPrefs(prefs: Prefs = usePrefsStore.getState()): void {
  const root = document.documentElement;
  const light = root.dataset.theme === 'light';
  const theme = resolvedEditorTheme(prefs, light);
  for (const [name, value] of Object.entries(theme.palette)) root.style.setProperty(`--code-${name}`, value);
  root.dataset.codeTheme = theme.dark ? 'dark' : 'light';
  root.style.setProperty('--code-font-size', `${prefs.editorFontSize}px`);
  root.style.setProperty('--code-line-height', String(LINE_HEIGHT[prefs.editorLineSpacing]));
  root.dataset.motion = motionReduced(prefs) ? 'reduce' : 'full';
  root.dataset.contrast = prefs.highContrast ? 'high' : 'normal';
  root.dataset.focus = prefs.strongFocus ? 'strong' : 'normal';
  root.dataset.links = prefs.underlineLinks ? 'underline' : 'plain';
  root.dataset.severity = prefs.colourBlindSeverity ? 'colourblind' : 'default';
  root.dataset.spacing = prefs.readableSpacing ? 'readable' : 'normal';
  root.dataset.minimap = prefs.minimap ? 'on' : 'off';
  root.dataset.blink = prefs.cursorBlink ? 'on' : 'off';
}

usePrefsStore.subscribe((state) => {
  const saved: Prefs = {
    editorTheme: state.editorTheme,
    editorFontSize: state.editorFontSize,
    editorLineSpacing: state.editorLineSpacing,
    minimap: state.minimap,
    autoClosePairs: state.autoClosePairs,
    autoCheckLocalDeps: state.autoCheckLocalDeps,
    motion: state.motion,
    highContrast: state.highContrast,
    strongFocus: state.strongFocus,
    underlineLinks: state.underlineLinks,
    colourBlindSeverity: state.colourBlindSeverity,
    readableSpacing: state.readableSpacing,
    cursorBlink: state.cursorBlink,
  };
  try {
    localStorage.setItem(STORAGE_KEY, JSON.stringify(saved));
  } catch {
    /* the preferences last for this session */
  }
  applyPrefs(state);
});

// The app theme (light or dark) decides "Match the app", and the system can
// change its reduced-motion setting while the app runs.
try {
  new MutationObserver(() => applyPrefs()).observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme'] });
  window.matchMedia('(prefers-reduced-motion: reduce)').addEventListener('change', () => applyPrefs());
} catch {
  /* not in a browser (tests) */
}
if (typeof document !== 'undefined') applyPrefs();
