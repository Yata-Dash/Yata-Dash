// utils/icons.ts — Font Awesome Pro fallback.
//
// Tracker defs use the EXACT icon classes the tracker sites use, many of
// which are FA Pro-only: Pro icons (fa-lobster, fa-squirrel, …) and Pro
// styles (Light, Thin, Duotone, and most icons in Regular). Users who drop
// Font Awesome Pro into static/fontawesome/ see the real icons. With the free
// set alone those classes draw nothing (no ::before rule for the style or the
// icon) or a box (free Regular's font lacks most icons).
//
// This module detects missing glyphs, from the stylesheet and a list of what the
// free fonts have (freeIcons.ts), and shows the free version of
// the same icon instead (Regular for outline styles, then Solid). An icon that
// is itself Pro-only shows a free look-alike (lookAlikes.ts), or a star when it
// has none. A MutationObserver covers every render
// path — grid, table, modals, popovers — with no per-render wiring. Start it
// ONLY after the stylesheet situation is settled (free CDN loaded, self-hosted
// Pro probe finished), or Pro icons would be "fixed" before their CSS arrives.

import { FREE_REGULAR, LOGOS } from './freeIcons';
import { LOOK_ALIKES } from './lookAlikes';

/** Shown when neither the icon, a free style of it nor a look-alike draws. */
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
export interface Probe { content: string; family: string; weight: string }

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

/** Whether a style's font has the icon. The stylesheet defines every icon for
 *  every style, but free Regular's font lacks most of them, and only Brands has
 *  the logos. A Pro font has the rest. Looked up rather than measured: browsers
 *  draw a missing glyph each in their own way, and some falsify what a page
 *  reads back from a canvas. */
export function fontHasIcon(p: Probe): boolean {
  if (/brands/i.test(p.family)) return true;
  const code = iconCode(p.content);
  if (LOGOS.has(code)) return false;
  return !(/ free\b/i.test(p.family) && p.weight === '400') || FREE_REGULAR.has(code);
}

/** True when the class draws a real glyph: its style has a ::before rule, its
 *  font loaded, and the font has the icon.
 *
 *  A rule alone isn't enough: with a PARTIAL self-hosted kit (css/ copied but
 *  some webfonts/ files missing) the codepoint is set but the font never
 *  loads, and the browser draws a tofu box. probeIconFonts() records those
 *  dead family/weight pairs so this treats them as glyph-less too. */
function hasGlyph(cls: string): boolean {
  const cached = glyphCache.get(cls);
  if (cached !== undefined) return cached;
  const p = probe(cls);
  const ok = hasContent(p) && !deadFontKeys.has(`${p.family}|${p.weight}`) && fontHasIcon(p);
  glyphCache.set(cls, ok);
  return ok;
}

/** The codepoint, in hex, of the glyph a computed content value draws, e.g.
 *  f093 for `"\f093" / ""`; '' when there is none. */
function iconCode(content: string): string {
  const m = /^"\\?([^"])/u.exec(content);
  return m ? m[1].codePointAt(0)!.toString(16) : '';
}

// ── Dead font detection (partial self-hosted kits) ──────────────────────────

/** One icon style whose font file failed to load. */
export interface DeadFontStyle {
  prefix: string; // fas | far | fal | fat | fad | fab
  family: string; // computed font-family, e.g. "Font Awesome 7 Pro"
  weight: string; // 900 | 400 | 300 | 100
  label: string;  // human-readable, e.g. "Light 300 (Font Awesome 7 Pro)"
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

/** What to try, best first, when an icon draws nothing: the free styles of the
 *  same icon, then of its look-alike. Logos exist only in Brands, so they have
 *  none. */
export function freeAlternatives(cls: string): string[] {
  const tokens = cls.split(/\s+/).filter(Boolean);
  const styles = tokens.filter(t => STYLE_CLASS.test(t));
  const rest = tokens.filter(t => !STYLE_CLASS.test(t));
  if (styles.some(t => BRAND_CLASS.test(t)) || !rest.some(t => t.startsWith('fa-'))) return [];
  const order = styles.some(t => OUTLINE_CLASS.test(t)) ? ['far', 'fas'] : ['fas'];
  const same = order.filter(s => styles.join(' ') !== s).map(s => [s, ...rest].join(' '));
  const icon = rest.find(t => LOOK_ALIKES.has(t.replace(/^fa-/, '')));
  if (!icon) return same;
  const alike = rest.map(t => t === icon ? `fa-${LOOK_ALIKES.get(icon.slice(3))}` : t);
  return [...same, ...order.map(s => [s, ...alike].join(' '))];
}

/** The class an icon shows: its own when it draws, else the first free
 *  alternative that draws, else the star (which keeps inline styles but
 *  not colour classes). */
export function resolveIcon(cls: string, draws: (cls: string) => boolean): string {
  if (draws(cls)) return cls;
  return freeAlternatives(cls).find(draws) ?? FALLBACK;
}

/** Icons changed here: the class asked for and the class shown. */
const swapped = new WeakMap<Element, { asked: string; shown: string }>();

const ICON = 'i[class*="fa-"]';

/** Show each fa-* icon under root (and root itself) as resolveIcon picks.
 *  Safe to run again: an icon swapped before is checked again from the class it
 *  asked for, and a class the app has set since is a new ask. */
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
    if (dead.length) {
      glyphCache.clear();
      fixupIcons(document);
      console.warn(
        `Yata: Font Awesome style(s) failed to load: ${dead.map(d => d.label).join(', ')} — ` +
        `affected icons show a fallback. If you self-host Font Awesome, copy the missing ` +
        `.woff2 files into static/fontawesome/webfonts/ (next to css/).`);
    }
    return dead;
  });
  return _probePromise;
}
