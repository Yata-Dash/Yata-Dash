// utils/icons.ts — Font Awesome Pro fallback.
//
// Tracker defs use the EXACT icon classes the tracker sites use, many of
// which are FA Pro-only: Pro icons (fa-lobster, fa-squirrel, …) and Pro
// styles (Light, Thin, Duotone, and most icons in Regular). Users who drop
// Font Awesome Pro into static/fontawesome/ see the real icons. With the free
// set alone those classes draw nothing (no ::before rule for the style or the
// icon) or a box (free Regular's font lacks most icons).
//
// This module detects missing glyphs at runtime and shows the free version of
// the same icon instead (Regular for outline styles, then Solid), or a star
// when the icon itself is Pro-only. A MutationObserver covers every render
// path — grid, table, modals, popovers — with no per-render wiring. Start it
// ONLY after the stylesheet situation is settled (free CDN loaded, self-hosted
// Pro probe finished), or Pro icons would be "fixed" before their CSS arrives.

/** Shown when neither the icon nor any free style of it draws. */
const FALLBACK = 'fas fa-star';

/** Amber globe marking an active tracker event (freeleech/announcement) —
 *  echoes the 🌐 most trackers use for "global" events. Inline SVG (not an
 *  FA class) so it renders regardless of icon-set state, stroked with
 *  var(--amber) so it follows themes. Replaced the old bell, which now
 *  exclusively means "unread notifications". */
export function eventGlobeSvg(extraStyle = ''): string {
  return `<svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="var(--amber)" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"${extraStyle ? ` style="${extraStyle}"` : ''}><circle cx="12" cy="12" r="10"/><path d="M2 12h20"/><path d="M12 2a15.3 15.3 0 0 1 4 10 15.3 15.3 0 0 1-4 10 15.3 15.3 0 0 1-4-10 15.3 15.3 0 0 1 4-10z"/></svg>`;
}

/** Eye-with-a-slash mark for a requirement that can't be tracked — the
 *  tracker doesn't report the stat, or it was never a stat to begin with.
 *  Shared by the targets rows (grid/detail) and the pathways requirement
 *  rows so "can't measure this" looks the same everywhere. */
export function unavailEyeSvg(cls: string): string {
  return `<svg class="${cls}" width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M17.94 17.94A10.07 10.07 0 0 1 12 20c-7 0-11-8-11-8a18.45 18.45 0 0 1 5.06-5.94M9.9 4.24A9.12 9.12 0 0 1 12 4c7 0 11 8 11 8a18.5 18.5 0 0 1-2.16 3.19m-6.72-1.07a3 3 0 1 1-4.24-4.24"/><path d="M1 1l22 22"/></svg>`;
}

/** class string → has a renderable glyph (cached — one probe per class). */
const glyphCache = new Map<string, boolean>();

let probeBox: HTMLElement | null = null;
let started = false;
/** Set once every style's font has loaded or failed: glyphs can then be checked
 *  in the fonts themselves, not only in the stylesheet. */
let fontsSettled = false;

function ensureProbeBox(): HTMLElement {
  if (!probeBox) {
    probeBox = document.createElement('div');
    // Rendered but invisible — display:none would suppress ::before styles.
    probeBox.style.cssText =
      'position:absolute;left:-9999px;top:-9999px;visibility:hidden;pointer-events:none';
    document.body.appendChild(probeBox);
  }
  return probeBox;
}

/** What a class's ::before draws: its computed content and font. */
interface Probe { content: string; family: string; weight: string }

function probe(cls: string): Probe {
  const el = document.createElement('i');
  el.className = cls;
  ensureProbeBox().appendChild(el);
  const style = getComputedStyle(el);
  const p = { content: getComputedStyle(el, '::before').content, family: style.fontFamily, weight: style.fontWeight };
  el.remove();
  return p;
}

/** A style's rule gives ::before its content. An icon's name alone (its --fa
 *  property) draws nothing: Free has no ::before rule for Light, Thin or Duotone. */
const hasContent = (p: Probe) => p.content !== 'none' && p.content !== 'normal';

/** True when the class draws a real glyph: its style has a ::before rule, its
 *  font loaded, and, once the fonts have settled, the font has the glyph (free
 *  Regular lacks most icons, and a Solid class can't draw a logo).
 *
 *  A rule alone isn't enough: with a PARTIAL self-hosted kit (css/ copied but
 *  some webfonts/ files missing) the codepoint is set but the font never
 *  loads, and the browser draws a tofu box. probeIconFonts() records those
 *  dead family/weight pairs so this treats them as glyph-less too. */
function hasGlyph(cls: string): boolean {
  const cached = glyphCache.get(cls);
  if (cached !== undefined) return cached;
  const p = probe(cls);
  const ok = hasContent(p) && !deadFontKeys.has(`${p.family}|${p.weight}`)
    && (!fontsSettled || fontHasGlyph(p));
  glyphCache.set(cls, ok);
  return ok;
}

/** The text of a computed content value's first string, e.g. the glyph in
 *  `"\f093" / ""`; '' when there is none. */
function firstString(content: string): string {
  const m = /^"((?:[^"\\]|\\.)*)"/.exec(content);
  return m ? m[1].replace(/\\(.)/g, '$1') : '';
}

// ── Glyph check ─────────────────────────────────────────────────────────────
// A browser draws a glyph the font lacks either with the font's own "missing"
// glyph, the same for every codepoint (Chromium, Safari), or as a box showing
// the codepoint, the same in every font (Firefox). Comparing on a canvas with
// a codepoint no font has, and with a font that doesn't exist, catches both.

const NO_GLYPH = '\u{10FFFD}';
const NO_FONT = 'yata-no-such-font';
const SIZE = 40;
let ink: CanvasRenderingContext2D | null = null;
let canvasTrusted: boolean | undefined;

function drawn(font: string, text: string): Uint8ClampedArray {
  const x = ink!;
  x.clearRect(0, 0, SIZE, SIZE);
  x.font = font;
  x.fillText(text, 4, SIZE / 2);
  return x.getImageData(0, 0, SIZE, SIZE).data;
}

function sameInk(a: Uint8ClampedArray, b: Uint8ClampedArray): boolean {
  for (let i = 3; i < a.length; i += 4) if (a[i] !== b[i]) return false;
  return true;
}

/** The canvas is trusted when the fallback star draws the same twice and
 *  unlike a missing glyph. A browser that blanks or randomises canvas reads
 *  (fingerprinting protection) fails this, and icons are then kept as they are. */
function canvasWorks(): boolean {
  if (canvasTrusted !== undefined) return canvasTrusted;
  canvasTrusted = false;
  try {
    const c = document.createElement('canvas');
    c.width = c.height = SIZE;
    ink = c.getContext('2d', { willReadFrequently: true });
    if (!ink) return false;
    ink.textBaseline = 'middle';
    const p = probe(FALLBACK), ch = firstString(p.content);
    if (!ch) return false;
    const font = `${p.weight} 24px ${p.family}`;
    const star = drawn(font, ch);
    canvasTrusted = sameInk(star, drawn(font, ch)) && !sameInk(star, drawn(font, NO_GLYPH));
  } catch { /* no usable canvas: keep icons as they are */ }
  return canvasTrusted;
}

/** False only when the icon's font is loaded and draws the glyph as a missing one. */
function fontHasGlyph(p: Probe): boolean {
  const ch = firstString(p.content);
  if (!ch || !canvasWorks()) return true;
  const font = `${p.weight} 24px ${p.family}`;
  if (!document.fonts.check(font, ch)) return true; // its font hasn't loaded: can't tell
  const glyph = drawn(font, ch);
  return !sameInk(glyph, drawn(font, NO_GLYPH)) && !sameInk(glyph, drawn(`${p.weight} 24px ${NO_FONT}`, ch));
}

// ── Dead font detection (partial self-hosted kits) ──────────────────────────

/** One icon style whose font file failed to load. */
export interface DeadFontStyle {
  prefix: string; // fas | far | fal | fat | fad | fab
  family: string; // computed font-family, e.g. "Font Awesome 6 Pro"
  weight: string; // 900 | 400 | 300 | 100
  label: string;  // human-readable, e.g. "Light 300 (Font Awesome 6 Pro)"
}

const WEIGHT_STYLE: Record<string, string> = {
  '100': 'Thin', '300': 'Light', '400': 'Regular', '900': 'Solid',
};

/** `${family}|${weight}` pairs whose font file failed to load. */
const deadFontKeys = new Set<string>();

/** First family name, unquoted/lowercased, for FontFace comparisons. */
const famNorm = (s: string) => s.split(',')[0].trim().replace(/^['"]|['"]$/g, '').toLowerCase();

/** Force-load the font behind each FA style prefix and record the ones that
 *  fail (missing/corrupt .woff2 in a self-hosted kit). A prefix with no CSS
 *  rule at all is skipped — the content probe in hasGlyph covers that. */
async function probeIconFonts(): Promise<DeadFontStyle[]> {
  const dead: DeadFontStyle[] = [];
  const seen = new Set<string>();
  for (const prefix of ['fas', 'far', 'fal', 'fat', 'fad', 'fab']) {
    const p = probe(`${prefix} fa-star`); // fa-star exists in every style
    if (!hasContent(p)) continue; // no CSS rule for this style — not a font issue
    const { family, weight } = p;
    const key = `${family}|${weight}`;
    if (seen.has(key)) continue;
    seen.add(key);
    // Find the exact @font-face declarations for this family+weight and
    // load them directly. (document.fonts.check() is unusable here: CSS font
    // matching happily substitutes the nearest weight, so a loaded Solid-900
    // face makes a check for the missing Light-300 come back true.)
    const target = famNorm(family);
    const w = parseInt(weight, 10) || 400;
    const faces: FontFace[] = [];
    document.fonts.forEach(f => {
      if (famNorm(f.family) !== target) return;
      const parts = String(f.weight).split(' ').map(p => parseInt(p, 10)).filter(n => !isNaN(n));
      if (parts.length) {
        const min = Math.min(...parts), max = Math.max(...parts);
        if (w < min || w > max) return;
      }
      faces.push(f);
    });
    let ok: boolean;
    if (faces.length) {
      await Promise.allSettled(faces.map(f => f.load()));
      ok = faces.some(f => f.status === 'loaded');
    } else {
      // No face declared at all -- fall back to a coarse check.
      const spec = `${weight} 16px ${family}`;
      try {
        await document.fonts.load(spec, '');
      } catch { /* treated as unavailable below */ }
      ok = document.fonts.check(spec, '');
    }
    if (!ok) {
      deadFontKeys.add(key);
      dead.push({
        prefix, family, weight,
        label: `${WEIGHT_STYLE[weight] ?? ''} ${weight} (${family.replace(/"/g, '')})`.trim(),
      });
    }
  }
  return dead;
}

// Style classes: short prefixes (fas, far, fal, fat, fad, fab, fass, fasl,
// fadl, …) and long names. The rest of a class string (the icon's fa-name,
// fa-fw, colour classes) carries over to an alternative.
const STYLE_CLASS = /^(fa[a-z]{1,5}|fa-(solid|regular|light|thin|duotone|sharp|sharp-duotone|brands|classic|semibold))$/;
// Outline styles (Light, Thin, Regular, in any family) try Regular first: an
// outline is closer to them than Solid is.
const OUTLINE_CLASS = /^(fa[sd]{0,2}[lrt]|fa-(light|thin|regular))$/;
const BRAND_CLASS = /^(fab|fa-brands)$/;

/** The free styles of the same icon to try, best first, when its own style
 *  draws nothing. Logos exist only in Brands, so they have none. */
export function freeAlternatives(cls: string): string[] {
  const tokens = cls.split(/\s+/).filter(Boolean);
  const styles = tokens.filter(t => STYLE_CLASS.test(t));
  const rest = tokens.filter(t => !STYLE_CLASS.test(t));
  if (styles.some(t => BRAND_CLASS.test(t)) || !rest.some(t => t.startsWith('fa-'))) return [];
  const order = styles.some(t => OUTLINE_CLASS.test(t)) ? ['far', 'fas'] : ['fas'];
  return order.filter(s => styles.join(' ') !== s).map(s => [s, ...rest].join(' '));
}

/** The class an icon shows: its own when it draws, else the first free style
 *  of the same icon that draws, else the star (which keeps inline styles but
 *  not colour classes). */
export function resolveIcon(cls: string, draws: (cls: string) => boolean): string {
  if (draws(cls)) return cls;
  return freeAlternatives(cls).find(draws) ?? FALLBACK;
}

/** Icons changed here: the class asked for and the class shown. */
const swapped = new WeakMap<Element, { asked: string; shown: string }>();

const ICON = 'i[class*="fa-"]';

/** Show each fa-* icon under root (and root itself) as resolveIcon picks.
 *  Safe to run again: an icon swapped before the fonts settled is checked
 *  again from the class it asked for, and a class the app has set since is a
 *  new ask. */
export function fixupIcons(root: ParentNode, draws: (cls: string) => boolean = hasGlyph): void {
  const icons = [...root.querySelectorAll<HTMLElement>(ICON)];
  const self = root as HTMLElement;
  if (typeof self.matches === 'function' && self.matches(ICON)) icons.push(self);
  for (const el of icons) {
    const prev = swapped.get(el);
    const asked = prev && prev.shown === el.className ? prev.asked : el.className;
    if (!asked) continue;
    const shown = resolveIcon(asked, draws);
    if (shown !== el.className) el.className = shown;
    if (shown === asked) swapped.delete(el);
    else swapped.set(el, { asked, shown });
  }
}

let _probePromise: Promise<DeadFontStyle[]> | null = null;

/**
 * Start the fallback engine: one full-document sweep now, then a
 * MutationObserver keeps fixing icons as the app re-renders. Also probes
 * the icon FONTS themselves — a partial self-hosted kit (missing .woff2
 * files) renders tofu boxes that the content probe can't see; once found,
 * the affected styles are re-swept into fallbacks.
 * Call AFTER the final icon stylesheet (free or self-hosted Pro) has loaded.
 * Resolves with the styles whose fonts failed to load ([] when all is well).
 */
export function startIconFallback(): Promise<DeadFontStyle[]> {
  if (started) return _probePromise ?? Promise.resolve([]);
  started = true;
  fixupIcons(document);
  const mo = new MutationObserver(muts => {
    for (const m of muts) {
      m.addedNodes.forEach(n => {
        if (n.nodeType === Node.ELEMENT_NODE) fixupIcons(n as Element);
      });
    }
  });
  mo.observe(document.body, { childList: true, subtree: true });

  _probePromise = probeIconFonts().then(dead => {
    // Every style's font has loaded or failed: re-check every icon, now in the
    // fonts too (a glyph free Regular lacks, a style whose font is dead).
    fontsSettled = true;
    glyphCache.clear();
    fixupIcons(document);
    if (dead.length) {
      console.warn(
        `Yata: Font Awesome style(s) failed to load: ${dead.map(d => d.label).join(', ')} — ` +
        `affected icons show a fallback. If you self-host Font Awesome, copy the missing ` +
        `.woff2 files into static/fontawesome/webfonts/ (next to css/).`);
    }
    return dead;
  });
  return _probePromise;
}
