#!/usr/bin/env node
// Sync all open-source commercial-safe fonts (SIL OFL / Apache-2.0 / MIT / UFL) into catalog.json
import fs from 'node:fs';
import path from 'node:path';

const ALLOWED_LICENSES = new Set(['OFL-1.1', 'Apache-2.0', 'MIT', 'UFL-1.0']);

// Map Fontsource subset tags into clean Global Writing Systems
function deriveScripts(subsets = []) {
  const scripts = new Set();
  for (const s of subsets) {
    if (s === 'latin' || s === 'latin-ext') scripts.add('latin');
    else if (s.startsWith('cyrillic')) scripts.add('cyrillic');
    else if (s.startsWith('greek')) scripts.add('greek');
    else if (s === 'arabic') scripts.add('arabic');
    else if (s === 'hebrew') scripts.add('hebrew');
    else if (s === 'thai') scripts.add('thai');
    else if (s === 'vietnamese') scripts.add('vietnamese');
    else if (s === 'devanagari' || s === 'bengali' || s === 'tamil' || s === 'telugu' || s === 'gujarati' || s === 'kannada' || s === 'malayalam') scripts.add('indic');
    else if (s === 'japanese') scripts.add('japanese');
    else if (s === 'korean') scripts.add('korean');
    else if (s === 'chinese-simplified') scripts.add('chinese-sc');
    else if (s === 'chinese-traditional' || s === 'chinese-hongkong') scripts.add('chinese-tc');
  }
  if (scripts.size === 0) scripts.add('latin');
  return [...scripts];
}

// Curated global popularity boosts so top high-craft fonts surface first across all scripts
const FEATURED_RANK = new Map([
  ['inter', 1000],
  ['roboto', 990],
  ['open-sans', 980],
  ['noto-sans', 975],
  ['plus-jakarta-sans', 970],
  ['poppins', 965],
  ['montserrat', 960],
  ['lato', 955],
  ['playfair-display', 950],
  ['merriweather', 945],
  ['jetbrains-mono', 940],
  ['fira-code', 935],
  ['noto-sans-sc', 995],
  ['noto-serif-sc', 985],
  ['noto-sans-tc', 990],
  ['noto-serif-tc', 980],
  ['noto-sans-jp', 995],
  ['noto-serif-jp', 985],
  ['m-plus-1p', 960],
  ['noto-sans-kr', 995],
  ['noto-serif-kr', 985],
  ['noto-sans-arabic', 995],
  ['cairo', 980],
  ['tajawal', 970],
  ['noto-sans-devanagari', 995],
  ['noto-sans-thai', 995],
  ['kanit', 975],
  ['prompt', 970],
  ['be-vietnam-pro', 980],
  ['rubik', 970],
  ['heebo', 965],
  ['zcool-xiaowei', 930],
  ['zcool-qingke-huangyou', 925],
  ['ma-shan-zheng', 920],
  ['long-cang', 915],
  ['lxgw-wenkai-tc', 940],
  ['space-grotesk', 935],
  ['dm-sans', 930],
  ['outfit', 925],
  ['manrope', 920],
  ['ibm-plex-sans', 915],
  ['source-serif-4', 910],
  ['caveat', 905],
  ['pacifico', 900],
  ['bebas-neue', 895],
  ['oswald', 890],
]);

const res = await fetch('https://api.fontsource.org/v1/fonts');
if (!res.ok) throw new Error(`Fontsource API failed: ${res.status}`);
const raw = await res.json();

const fonts = raw
  .filter((f) => f.type === 'google' && ALLOWED_LICENSES.has(f.license))
  .map((f) => {
    const scripts = deriveScripts(f.subsets);
    const weights = Array.isArray(f.weights) && f.weights.length > 0 ? f.weights : [400];
    const rank =
      (FEATURED_RANK.get(f.id) || 0) +
      (f.variable ? 40 : 0) +
      Math.min(weights.length * 8, 60) +
      Math.min(scripts.length * 10, 40);
    return {
      id: f.id,
      family: f.family,
      category: f.category || 'sans-serif',
      scripts,
      weights,
      variable: Boolean(f.variable),
      license: f.license,
      rank,
    };
  })
  .sort((a, b) => b.rank - a.rank || a.family.localeCompare(b.family));

const catalog = {
  version: 1,
  updatedAt: new Date().toISOString(),
  total: fonts.length,
  mirrorBase: 'https://fonts.photodew.com',
  fonts,
};

const outPath = path.resolve(process.cwd(), 'catalog.json');
fs.writeFileSync(outPath, JSON.stringify(catalog));
console.log(`Generated ${outPath}: ${fonts.length} commercial-safe open-source fonts (${(fs.statSync(outPath).size / 1024).toFixed(1)} KB)`);
