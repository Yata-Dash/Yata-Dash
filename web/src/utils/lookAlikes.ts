// utils/lookAlikes.ts — what an icon that only Font Awesome Pro has shows
// without Pro: the free icon nearest to it in shape, else in meaning. Names
// without their fa-, keyed by the name the definitions use. No company logos:
// on a rank they would read as that company.
//
// An icon that isn't here shows a star. `node tools/freeicons.mjs` checks that
// every icon named on the right is free, and lists the definitions' icons that
// still show a star.
const PAIRS = {
  // People
  'alien': 'spaghetti-monster-flying',
  'face-cowboy-hat': 'hat-cowboy',
  'face-tongue-money': 'face-grin-tongue',
  'helmet-battle': 'chess-knight',
  'user-alien': 'spaghetti-monster-flying',
  'user-beard': 'user-graduate',
  'user-beard-bolt': 'user-gear',
  'user-bounty-hunter': 'user-secret',
  'user-crown': 'chess-king',
  'user-helmet-safety': 'helmet-safety',
  'user-hoodie': 'user-ninja',
  'user-pilot-tie': 'user-tie',
  'user-robot-xmarks': 'robot',
  'user-tie-hair': 'user-tie',
  'user-visor': 'user-ninja',

  // Animals
  'cat-space': 'cat',
  'crab': 'spider',
  'dolphin': 'otter',
  'fish-bones': 'fish',
  'lobster': 'shrimp',
  'paw-claws': 'paw',
  'rabbit': 'cat',
  'ram': 'cow',
  'skull-cow': 'skull',
  'squid': 'spaghetti-monster-flying',
  'squirrel': 'otter',
  'turtle': 'frog',
  'whale': 'water',

  // Space
  'galaxy': 'hurricane',
  'planet-ringed': 'globe',
  'robot-astromech': 'robot',
  'rocket-launch': 'rocket',
  'space-station-moon': 'moon',
  'space-station-moon-alt': 'moon',
  'space-station-moon-construction': 'circle-half-stroke',
  'sparkle': 'diamond',
  'sparkles': 'wand-magic-sparkles',
  'star-sharp': 'star',
  'star-shooting': 'meteor',
  'starfighter': 'jet-fighter-up',
  'starfighter-twin-ion-engine': 'jet-fighter',
  'starfighter-twin-ion-engine-advanced': 'plane-up',
  'starship-freighter': 'shuttle-space',
  'sun-bright': 'sun',
  'sword-laser': 'wand-magic',
  'sword-laser-alt': 'wand-magic-sparkles',

  // Places and things
  'badge-check': 'circle-check',
  'book-heart': 'book-bookmark',
  'boot': 'shoe-prints',
  'box-open-full': 'box-open',
  'camera-movie': 'video',
  'cards': 'clone',
  'cassette-vhs': 'film',
  'chess-queen-piece': 'chess-queen',
  'chevron-double-up': 'angles-up',
  'chevrons-up': 'angles-up',
  'circle-parking': 'square-parking',
  'forklift': 'dolly',
  'globe-snow': 'snowman',
  'hammer-war': 'hammer',
  'hand-holding-box': 'hand-holding',
  'hand-holding-seedling': 'hand-holding-droplet',
  'home-heart': 'house',
  'island-tropical': 'umbrella-beach',
  'lightbulb-exclamation': 'lightbulb',
  'mountains': 'mountain',
  'pickaxe': 'hammer',
  'popcorn': 'bucket',
  'rectangle-terminal': 'terminal',
  'scroll-old': 'scroll',
  'shield-check': 'shield-halved',
  'square-quote': 'quote-left',
  'square-terminal': 'terminal',
  'tachometer-slow': 'gauge-simple',
  'traffic-light-stop': 'traffic-light',
  'usb-drive': 'sd-card',
  'video-plus': 'video',
  'warehouse-full': 'warehouse',
};

export const LOOK_ALIKES: ReadonlyMap<string, string> = new Map(Object.entries(PAIRS));
