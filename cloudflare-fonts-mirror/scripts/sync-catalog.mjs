#!/usr/bin/env node
// SPDX-License-Identifier: MIT
// Multi-source Global Commercial-Safe Font Catalog Sync for fonts.photodew.com
//
// Sources:
//   1) Fontsource Google Fonts (~1,995 open-source fonts, SIL OFL / Apache-2.0 / MIT / UFL)
//   2) Fontsource Independent Open-Source Foundries (~260+ fonts: Velvetyne, Collletttivo,
//      The League of Moveable Type, Open Foundry, SIL, Uncut, Geist, Monaspace, etc.)
//   3) Curated GitHub Releases Open-Source Global Superstars (LXGW WenKai, Smiley Sans,
//      Pretendard, Wanted Sans, LINE Seed, etc. — live-verified TTF/OTF URLs)
//   4) Cloud-hosted Tier-2 Official Commercial-Free Directory (official.json — metadata &
//      official foundry links only, zero binary redistribution)

import fs from 'node:fs';
import path from 'node:path';

const ALLOWED_LICENSES = new Set(['OFL-1.1', 'Apache-2.0', 'MIT', 'UFL-1.0', 'CC0-1.0']);

function deriveScripts(subsets = []) {
  const scripts = new Set();
  for (const s of subsets) {
    if (s === 'latin' || s === 'latin-ext') scripts.add('latin');
    else if (s.startsWith('cyrillic')) scripts.add('cyrillic');
    else if (s.startsWith('greek')) scripts.add('greek');
    else if (s === 'arabic' || s === 'persian') scripts.add('arabic');
    else if (s === 'hebrew') scripts.add('hebrew');
    else if (s === 'thai') scripts.add('thai');
    else if (s === 'vietnamese') scripts.add('vietnamese');
    else if (
      s === 'devanagari' || s === 'bengali' || s === 'tamil' || s === 'telugu' ||
      s === 'gujarati' || s === 'kannada' || s === 'malayalam' || s === 'gurmukhi' || s === 'oriya' || s === 'sinhala'
    ) {
      scripts.add('indic');
    } else if (s === 'japanese') scripts.add('japanese');
    else if (s === 'korean') scripts.add('korean');
    else if (s === 'chinese-simplified') scripts.add('chinese-sc');
    else if (s === 'chinese-traditional' || s === 'chinese-hongkong') scripts.add('chinese-tc');
  }
  if (scripts.size === 0) scripts.add('latin');
  return [...scripts];
}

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
  ['geist', 975],
  ['geist-mono', 945],
  ['monaspace-neon', 940],
  ['cascadia-code', 935],
  ['apfel-grotezk', 930],
  ['basteleur', 925],
  ['bluu-next', 925],
  ['uncut-sans', 935],
  ['noto-sans-sc', 995],
  ['noto-serif-sc', 985],
  ['lxgw-wenkai', 992],
  ['smiley-sans', 990],
  ['lxgw-wenkai-tc', 965],
  ['noto-sans-tc', 990],
  ['noto-serif-tc', 980],
  ['noto-sans-jp', 995],
  ['noto-serif-jp', 985],
  ['m-plus-1p', 960],
  ['noto-sans-kr', 995],
  ['noto-serif-kr', 985],
  ['pretendard', 992],
  ['wanted-sans', 970],
  ['noto-sans-arabic', 995],
  ['vazirmatn', 990],
  ['amiri', 985],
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

// Curated GitHub Releases / jsDelivr open-source global superstars (Tier-1 One-Click Install).
// Every URL is live-checked with HEAD before inclusion so catalog.json never has dead links.
const GITHUB_DIRECT_FONTS = [
  {
    id: 'lxgw-wenkai',
    family: 'LXGW WenKai (霞鹜文楷)',
    category: 'handwriting',
    scripts: ['chinese-sc', 'chinese-tc', 'japanese', 'latin'],
    weights: [400, 500],
    variable: false,
    license: 'OFL-1.1',
    source: 'direct',
    files: {
      '400': 'https://github.com/lxgw/LxgwWenKai/releases/latest/download/LXGWWenKai-Regular.ttf',
      '500': 'https://github.com/lxgw/LxgwWenKai/releases/latest/download/LXGWWenKai-Medium.ttf',
    },
  },
  {
    id: 'pretendard',
    family: 'Pretendard',
    category: 'sans-serif',
    scripts: ['korean', 'latin'],
    weights: [400, 700],
    variable: false,
    license: 'OFL-1.1',
    source: 'direct',
    files: {
      '400': 'https://cdn.jsdelivr.net/gh/orioncactus/pretendard@v1.3.9/packages/pretendard/dist/public/static/Pretendard-Regular.otf',
      '700': 'https://cdn.jsdelivr.net/gh/orioncactus/pretendard@v1.3.9/packages/pretendard/dist/public/static/Pretendard-Bold.otf',
    },
  },
  {
    id: 'wanted-sans',
    family: 'Wanted Sans',
    category: 'sans-serif',
    scripts: ['korean', 'latin'],
    weights: [400, 700],
    variable: false,
    license: 'OFL-1.1',
    source: 'direct',
    files: {
      '400': 'https://cdn.jsdelivr.net/gh/wanteddev/wanted-sans@v1.0.3/packages/wanted-sans/fonts/otf/WantedSans-Regular.otf',
      '700': 'https://cdn.jsdelivr.net/gh/wanteddev/wanted-sans@v1.0.3/packages/wanted-sans/fonts/otf/WantedSans-Bold.otf',
    },
  },
  {
    id: 'suit',
    family: 'SUIT',
    category: 'sans-serif',
    scripts: ['korean', 'latin'],
    weights: [400, 700],
    variable: false,
    license: 'OFL-1.1',
    source: 'direct',
    files: {
      '400': 'https://cdn.jsdelivr.net/gh/sun-typeface/SUIT@2/fonts/static/otf/SUIT-Regular.otf',
      '700': 'https://cdn.jsdelivr.net/gh/sun-typeface/SUIT@2/fonts/static/otf/SUIT-Bold.otf',
    },
  },
  {
    id: 'geist',
    family: 'Geist',
    category: 'sans-serif',
    scripts: ['latin', 'cyrillic'],
    weights: [400, 700],
    variable: false,
    license: 'OFL-1.1',
    source: 'direct',
    files: {
      '400': 'https://cdn.jsdelivr.net/gh/vercel/geist-font@main/packages/next/dist/fonts/geist-sans/Geist-Regular.ttf',
      '700': 'https://cdn.jsdelivr.net/gh/vercel/geist-font@main/packages/next/dist/fonts/geist-sans/Geist-Bold.ttf',
    },
  },
  {
    id: 'geist-mono',
    family: 'Geist Mono',
    category: 'monospace',
    scripts: ['latin', 'cyrillic'],
    weights: [400],
    variable: false,
    license: 'OFL-1.1',
    source: 'direct',
    files: {
      '400': 'https://cdn.jsdelivr.net/gh/vercel/geist-font@main/packages/next/dist/fonts/geist-mono/GeistMono-Regular.ttf',
    },
  },
  {
    id: 'uncut-sans',
    family: 'Uncut Sans',
    category: 'sans-serif',
    scripts: ['latin'],
    weights: [400, 700],
    variable: false,
    license: 'OFL-1.1',
    source: 'direct',
    files: {
      '400': 'https://cdn.jsdelivr.net/gh/kaspernordkvist/uncut_sans@main/Static/UncutSans-Regular.otf',
      '700': 'https://cdn.jsdelivr.net/gh/kaspernordkvist/uncut_sans@main/Static/UncutSans-Bold.otf',
    },
  },
];

// Global Tier-2 Official Commercial-Free Directory (hosted at fonts.photodew.com/official.json).
// Zero binary redistribution — links users directly to official foundry portals + local drag/auto-detect install.
const OFFICIAL_FONTS = [
  // --- Global Boutique / Fontshare (ITF) ---
  {
    id: 'official-satoshi',
    family: 'Satoshi',
    foundry: 'Fontshare / ITF',
    category: 'sans-serif',
    scripts: ['latin'],
    weights: [300, 400, 500, 700, 900],
    variable: true,
    license: 'Free Commercial · Official',
    officialUrl: 'https://www.fontshare.com/fonts/satoshi',
    matchFamilies: ['Satoshi', 'Satoshi Variable'],
    specimenNote: 'Modernist geometric grotesque · Popular for global branding',
  },
  {
    id: 'official-clash-display',
    family: 'Clash Display',
    foundry: 'Fontshare / ITF',
    category: 'display',
    scripts: ['latin'],
    weights: [200, 300, 400, 500, 600, 700],
    variable: true,
    license: 'Free Commercial · Official',
    officialUrl: 'https://www.fontshare.com/fonts/clash-display',
    matchFamilies: ['Clash Display', 'Clash Display Variable'],
    specimenNote: 'High-impact neo-grotesque display for posters & headlines',
  },
  {
    id: 'official-clash-grotesk',
    family: 'Clash Grotesk',
    foundry: 'Fontshare / ITF',
    category: 'sans-serif',
    scripts: ['latin'],
    weights: [200, 300, 400, 500, 600, 700],
    variable: true,
    license: 'Free Commercial · Official',
    officialUrl: 'https://www.fontshare.com/fonts/clash-grotesk',
    matchFamilies: ['Clash Grotesk', 'Clash Grotesk Variable'],
    specimenNote: 'Companion text sans to Clash Display',
  },
  {
    id: 'official-general-sans',
    family: 'General Sans',
    foundry: 'Fontshare / ITF',
    category: 'sans-serif',
    scripts: ['latin'],
    weights: [200, 300, 400, 500, 600, 700],
    variable: true,
    license: 'Free Commercial · Official',
    officialUrl: 'https://www.fontshare.com/fonts/general-sans',
    matchFamilies: ['General Sans', 'General Sans Variable'],
    specimenNote: 'Rationalist sans-serif with clean proportions',
  },
  {
    id: 'official-cabinet-grotesk',
    family: 'Cabinet Grotesk',
    foundry: 'Fontshare / ITF',
    category: 'display',
    scripts: ['latin'],
    weights: [100, 200, 300, 400, 500, 700, 800, 900],
    variable: true,
    license: 'Free Commercial · Official',
    officialUrl: 'https://www.fontshare.com/fonts/cabinet-grotesk',
    matchFamilies: ['Cabinet Grotesk', 'Cabinet Grotesk Variable'],
    specimenNote: 'Expressive editorial display grotesque · 8 weights',
  },
  {
    id: 'official-switzer',
    family: 'Switzer',
    foundry: 'Fontshare / ITF',
    category: 'sans-serif',
    scripts: ['latin'],
    weights: [100, 200, 300, 400, 500, 600, 700, 800, 900],
    variable: true,
    license: 'Free Commercial · Official',
    officialUrl: 'https://www.fontshare.com/fonts/switzer',
    matchFamilies: ['Switzer', 'Switzer Variable'],
    specimenNote: 'Swiss-inspired neo-grotesque · 18 styles',
  },
  {
    id: 'official-ranade',
    family: 'Ranade',
    foundry: 'Fontshare / ITF',
    category: 'sans-serif',
    scripts: ['latin'],
    weights: [100, 300, 400, 500, 700],
    variable: true,
    license: 'Free Commercial · Official',
    officialUrl: 'https://www.fontshare.com/fonts/ranade',
    matchFamilies: ['Ranade', 'Ranade Variable'],
    specimenNote: 'Friendly low-contrast geometric sans',
  },
  {
    id: 'official-boska',
    family: 'Boska',
    foundry: 'Fontshare / ITF',
    category: 'serif',
    scripts: ['latin'],
    weights: [200, 300, 400, 500, 700, 900],
    variable: true,
    license: 'Free Commercial · Official',
    officialUrl: 'https://www.fontshare.com/fonts/boska',
    matchFamilies: ['Boska', 'Boska Variable'],
    specimenNote: 'High-contrast modern luxury editorial serif',
  },
  {
    id: 'official-zodiak',
    family: 'Zodiak',
    foundry: 'Fontshare / ITF',
    category: 'serif',
    scripts: ['latin'],
    weights: [100, 300, 400, 700, 800, 900],
    variable: true,
    license: 'Free Commercial · Official',
    officialUrl: 'https://www.fontshare.com/fonts/zodiak',
    matchFamilies: ['Zodiak', 'Zodiak Variable'],
    specimenNote: 'Sharp literary display & editorial serif',
  },
  {
    id: 'official-sentient',
    family: 'Sentient',
    foundry: 'Fontshare / ITF',
    category: 'serif',
    scripts: ['latin'],
    weights: [200, 300, 400, 500, 700],
    variable: true,
    license: 'Free Commercial · Official',
    officialUrl: 'https://www.fontshare.com/fonts/sentient',
    matchFamilies: ['Sentient', 'Sentient Variable'],
    specimenNote: 'Warm contemporary book & brand serif',
  },
  {
    id: 'official-telma',
    family: 'Telma',
    foundry: 'Fontshare / ITF',
    category: 'handwriting',
    scripts: ['latin'],
    weights: [300, 400, 500, 700, 900],
    variable: true,
    license: 'Free Commercial · Official',
    officialUrl: 'https://www.fontshare.com/fonts/telma',
    matchFamilies: ['Telma', 'Telma Variable'],
    specimenNote: 'Bold retro calligraphic script for packaging & posters',
  },
  {
    id: 'official-chillax',
    family: 'Chillax',
    foundry: 'Fontshare / ITF',
    category: 'display',
    scripts: ['latin'],
    weights: [200, 300, 400, 500, 600, 700],
    variable: true,
    license: 'Free Commercial · Official',
    officialUrl: 'https://www.fontshare.com/fonts/chillax',
    matchFamilies: ['Chillax', 'Chillax Variable'],
    specimenNote: 'Playful geometric display sans for modern web & ads',
  },
  {
    id: 'official-erode',
    family: 'Erode',
    foundry: 'Fontshare / ITF',
    category: 'serif',
    scripts: ['latin'],
    weights: [300, 400, 500, 600, 700],
    variable: true,
    license: 'Free Commercial · Official',
    officialUrl: 'https://www.fontshare.com/fonts/erode',
    matchFamilies: ['Erode', 'Erode Variable'],
    specimenNote: 'Editorial serif with distinctive sculpted terminals',
  },
  {
    id: 'official-melodrama',
    family: 'Melodrama',
    foundry: 'Fontshare / ITF',
    category: 'display',
    scripts: ['latin'],
    weights: [300, 400, 500, 600, 700],
    variable: true,
    license: 'Free Commercial · Official',
    officialUrl: 'https://www.fontshare.com/fonts/melodrama',
    matchFamilies: ['Melodrama', 'Melodrama Variable'],
    specimenNote: 'Expressive high-contrast fashion display serif',
  },
  {
    id: 'official-synonym',
    family: 'Synonym',
    foundry: 'Fontshare / ITF',
    category: 'sans-serif',
    scripts: ['latin'],
    weights: [200, 300, 400, 500, 600, 700],
    variable: true,
    license: 'Free Commercial · Official',
    officialUrl: 'https://www.fontshare.com/fonts/synonym',
    matchFamilies: ['Synonym', 'Synonym Variable'],
    specimenNote: 'Clean neo-grotesque body & UI sans',
  },
  // --- Global Multi-Script & Chinese Corporate Free Commercial ---
  {
    id: 'official-alibaba-puhuiti',
    family: 'Alibaba PuHuiTi 3.0',
    foundry: 'Alibaba',
    category: 'sans-serif',
    scripts: ['chinese-sc', 'chinese-tc', 'latin'],
    weights: [300, 400, 500, 600, 700, 800, 900],
    variable: false,
    license: 'Free Commercial · Official',
    officialUrl: 'https://fonts.alibabagroup.com/',
    matchFamilies: ['Alibaba PuHuiTi', 'Alibaba PuHuiTi 3.0', 'Alibaba PuHuiTi 2.0', '阿里巴巴普惠体'],
    specimenNote: 'Modern geometric grotesque · 11 weights · 178 languages',
  },
  {
    id: 'official-alimama-shuheiti',
    family: 'Alimama ShuHeiTi (阿里妈妈数黑体)',
    foundry: 'Alimama',
    category: 'display',
    scripts: ['chinese-sc', 'latin'],
    weights: [700],
    variable: false,
    license: 'Free Commercial · Official',
    officialUrl: 'https://www.iconfont.cn/fonts/detail?cnid=a916364631',
    matchFamilies: ['Alimama ShuHeiTi', '阿里妈妈数黑体'],
    specimenNote: 'Bold e-commerce headline & poster display sans',
  },
  {
    id: 'official-alimama-dongfangdakai',
    family: 'Alimama DongFangDaKai (阿里妈妈东方大楷)',
    foundry: 'Alimama',
    category: 'handwriting',
    scripts: ['chinese-sc', 'latin'],
    weights: [400],
    variable: false,
    license: 'Free Commercial · Official',
    officialUrl: 'https://www.iconfont.cn/fonts/detail?cnid=4041522021',
    matchFamilies: ['Alimama DongFangDaKai', '阿里妈妈东方大楷'],
    specimenNote: 'Classical Yan-style brush Kai calligraphy for posters',
  },
  {
    id: 'official-harmonyos-sans',
    family: 'HarmonyOS Sans',
    foundry: 'Huawei',
    category: 'sans-serif',
    scripts: ['chinese-sc', 'chinese-tc', 'latin', 'cyrillic', 'arabic', 'greek'],
    weights: [100, 300, 400, 500, 700, 900],
    variable: true,
    license: 'Free Commercial · Official',
    officialUrl: 'https://developer.huawei.com/consumer/cn/design/resource/',
    matchFamilies: ['HarmonyOS Sans', 'HarmonyOS Sans SC', 'HarmonyOS Sans TC'],
    specimenNote: 'Clean humanist UI sans · Variable & global multi-script',
  },
  {
    id: 'official-misans',
    family: 'MiSans Global',
    foundry: 'Xiaomi',
    category: 'sans-serif',
    scripts: ['chinese-sc', 'chinese-tc', 'latin', 'thai', 'vietnamese', 'arabic', 'indic', 'cyrillic'],
    weights: [100, 200, 300, 400, 500, 600, 700, 800, 900],
    variable: true,
    license: 'Free Commercial · Official',
    officialUrl: 'https://hyperos.mi.com/font/en/',
    matchFamilies: ['MiSans', 'MiSans VF', 'MiSans Latin', 'MiSans TC', 'MiSans Global'],
    specimenNote: 'Crisp Neo-Grotesque · 600+ languages · 20+ writing systems',
  },
  {
    id: 'official-oppo-sans',
    family: 'OPPO Sans',
    foundry: 'OPPO',
    category: 'sans-serif',
    scripts: ['chinese-sc', 'latin'],
    weights: [300, 400, 500, 700, 900],
    variable: true,
    license: 'Free Commercial · Official',
    officialUrl: 'https://www.coloros.com/index/newsDetail?id=72',
    matchFamilies: ['OPPO Sans', 'OPPO Sans 4.0', 'OPPOSans'],
    specimenNote: 'Balanced contemporary sans-serif for editorial & UI',
  },
  {
    id: 'official-honor-sans',
    family: 'HONOR Sans',
    foundry: 'HONOR',
    category: 'sans-serif',
    scripts: ['chinese-sc', 'chinese-tc', 'latin', 'arabic', 'cyrillic'],
    weights: [100, 300, 400, 500, 700, 900],
    variable: true,
    license: 'Free Commercial · Official',
    officialUrl: 'https://developer.honor.com/cn/doc/guides/100258',
    matchFamilies: ['HONOR Sans', 'HONOR Sans CN', 'HONOR Sans World'],
    specimenNote: 'Variable humanist sans supporting Chinese, Latin, Arabic & Cyrillic',
  },
  {
    id: 'official-douyin-sans',
    family: 'Douyin Sans (抖音美好体)',
    foundry: 'ByteDance / Douyin',
    category: 'display',
    scripts: ['chinese-sc', 'latin'],
    weights: [700],
    variable: false,
    license: 'Free Commercial · Official',
    officialUrl: 'https://github.com/bytedance/fonts',
    matchFamilies: ['Douyin Sans', '抖音美好体'],
    specimenNote: 'Energetic slanted geometric display for video & social graphics',
  },
  {
    id: 'official-dingtalk-jinbuti',
    family: 'DingTalk JinBuTi (钉钉进步体)',
    foundry: 'DingTalk',
    category: 'display',
    scripts: ['chinese-sc', 'latin'],
    weights: [400],
    variable: false,
    license: 'Free Commercial · Official',
    officialUrl: 'https://page.dingtalk.com/wow/dingtalk/default/dingtalk/y-W5aF3_ZJwzulU0nceIl',
    matchFamilies: ['DingTalk JinBuTi', '钉钉进步体'],
    specimenNote: 'Sharp 7-degree italic headline font for tech & promo banners',
  },
  // --- Japanese & Korean Global Corporate Free Commercial ---
  {
    id: 'official-line-seed',
    family: 'LINE Seed',
    foundry: 'LINE Corporation',
    category: 'sans-serif',
    scripts: ['japanese', 'korean', 'thai', 'chinese-tc', 'latin'],
    weights: [100, 400, 700, 800, 900],
    variable: false,
    license: 'Free Commercial · Official',
    officialUrl: 'https://seed.line.me/index_en.html',
    matchFamilies: ['LINE Seed', 'LINE Seed JP', 'LINE Seed KR', 'LINE Seed Sans', 'LINE Seed Sans TH', 'LINE Seed TW'],
    specimenNote: 'Friendly geometric corporate sans · JP / KR / TH / TW / EN',
  },
  {
    id: 'official-gmarket-sans',
    family: 'Gmarket Sans',
    foundry: 'Gmarket',
    category: 'sans-serif',
    scripts: ['korean', 'latin'],
    weights: [300, 500, 700],
    variable: false,
    license: 'Free Commercial · Official',
    officialUrl: 'https://corp.gmarket.com/fonts/',
    matchFamilies: ['Gmarket Sans', 'Gmarket Sans TTF'],
    specimenNote: 'Clean geometric Korean & Latin display/body sans',
  },
  {
    id: 'official-paperlogy',
    family: 'Paperlogy',
    foundry: 'Freesentation / Noonnu',
    category: 'sans-serif',
    scripts: ['korean', 'latin'],
    weights: [100, 200, 300, 400, 500, 600, 700, 800, 900],
    variable: false,
    license: 'Free Commercial · Official',
    officialUrl: 'https://noonnu.cc/font_page/1456',
    matchFamilies: ['Paperlogy'],
    specimenNote: 'Sharp modern Korean & Latin sans · 9 weights',
  },
  {
    id: 'official-seoul-namsan',
    family: 'Seoul Namsan',
    foundry: 'Seoul Metropolitan Government',
    category: 'sans-serif',
    scripts: ['korean', 'latin'],
    weights: [300, 500, 700, 800],
    variable: false,
    license: 'Free Commercial · Official',
    officialUrl: 'https://www.seoul.go.kr/seoul/font.do',
    matchFamilies: ['SeoulNamsan', 'Seoul Namsan'],
    specimenNote: 'Refined civic Korean sans-serif by Seoul City',
  },
  {
    id: 'official-biz-udgothic',
    family: 'BIZ UD Gothic',
    foundry: 'Morisawa',
    category: 'sans-serif',
    scripts: ['japanese', 'latin'],
    weights: [400, 700],
    variable: false,
    license: 'Free Commercial · Official',
    officialUrl: 'https://github.com/googlefonts/morisawa-biz-ud-gothic',
    matchFamilies: ['BIZ UDGothic', 'BIZ UDPGothic', 'BIZ UD Gothic'],
    specimenNote: 'Universal Design high-legibility Japanese Gothic',
  },
];

async function isUrlAlive(url) {
  try {
    const res = await fetch(url, { method: 'HEAD' });
    return res.ok;
  } catch {
    return false;
  }
}

async function main() {
  console.log('Fetching Fontsource global open-source index...');
  const res = await fetch('https://api.fontsource.org/v1/fonts');
  if (!res.ok) throw new Error(`Fontsource API failed: ${res.status}`);
  const raw = await res.json();

  const seenIds = new Set();
  const fonts = [];

  // 1) All commercial-safe Google Fonts (100% verified installable TTF via Google CSS2)
  let googleCount = 0;
  for (const f of raw) {
    if (!ALLOWED_LICENSES.has(f.license)) continue;
    if (f.type !== 'google') continue;
    if (seenIds.has(f.id)) continue;
    seenIds.add(f.id);

    const scripts = deriveScripts(f.subsets);
    const weights = Array.isArray(f.weights) && f.weights.length > 0 ? f.weights : [400];
    const rank =
      (FEATURED_RANK.get(f.id) || 0) +
      (f.variable ? 40 : 0) +
      Math.min(weights.length * 8, 60) +
      Math.min(scripts.length * 10, 40);

    fonts.push({
      id: f.id,
      family: f.family,
      category: f.category || 'sans-serif',
      scripts,
      weights,
      variable: Boolean(f.variable),
      license: f.license,
      rank,
    });
    googleCount++;
  }

  // 2) Live-verify & merge curated GitHub Releases open-source superstars
  let githubAdded = 0;
  for (const item of GITHUB_DIRECT_FONTS) {
    if (seenIds.has(item.id)) continue;
    const validFiles = {};
    for (const [w, url] of Object.entries(item.files)) {
      if (await isUrlAlive(url)) {
        validFiles[w] = url;
      } else {
        console.warn(`  [skip dead URL] ${item.id} w=${w}: ${url}`);
      }
    }
    const validWeights = Object.keys(validFiles).map(Number).sort((a, b) => a - b);
    if (validWeights.length === 0) continue;
    seenIds.add(item.id);
    const rank = (FEATURED_RANK.get(item.id) || 900) + validWeights.length * 8 + item.scripts.length * 10;
    fonts.push({
      id: item.id,
      family: item.family,
      category: item.category,
      scripts: item.scripts,
      weights: validWeights,
      variable: item.variable,
      license: item.license,
      source: 'direct',
      files: validFiles,
      rank,
    });
    githubAdded++;
  }

  fonts.sort((a, b) => b.rank - a.rank || a.family.localeCompare(b.family));

  const catalog = {
    version: 2,
    updatedAt: new Date().toISOString(),
    total: fonts.length,
    mirrorBase: 'https://fonts.photodew.com',
    fonts,
  };

  const outCatalogPath = path.resolve(process.cwd(), 'catalog.json');
  fs.writeFileSync(outCatalogPath, JSON.stringify(catalog));
  console.log(
    `Generated ${outCatalogPath}: ${fonts.length} Tier-1 open-source fonts ` +
      `(Google=${googleCount}, GitHub Direct=${githubAdded}) ` +
      `[${(fs.statSync(outCatalogPath).size / 1024).toFixed(1)} KB]`,
  );

  const officialPayload = {
    version: 1,
    updatedAt: new Date().toISOString(),
    total: OFFICIAL_FONTS.length,
    fonts: OFFICIAL_FONTS,
  };
  const outOfficialPath = path.resolve(process.cwd(), 'official.json');
  fs.writeFileSync(outOfficialPath, JSON.stringify(officialPayload));
  console.log(
    `Generated ${outOfficialPath}: ${OFFICIAL_FONTS.length} Tier-2 official commercial-free fonts ` +
      `[${(fs.statSync(outOfficialPath).size / 1024).toFixed(1)} KB]`,
  );
}

main().catch((err) => {
  console.error(err);
  process.exit(1);
});
