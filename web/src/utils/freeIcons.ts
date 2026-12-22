// Written by tools/freeicons.mjs from Font Awesome Free 7.3.1. Don't edit it.
export const FREE_VERSION = '7.3.1';

const set = (codes: string) => new Set(codes.trim().split(/\s+/));

/** Codepoints free Regular's font has: a fraction of what the stylesheet names. */
export const FREE_REGULAR: ReadonlySet<string> = set(`
  e185 f004 f005 f007 f015 f017 f022 f024 f025 f02e f030 f03e f044 f057 f058 f059 f06e f070 f073
  f075 f07b f07c f080 f086 f089 f094 f09d f0a0 f0a4 f0a5 f0a6 f0a7 f0c2 f0c5 f0c7 f0c8 f0d1 f0e0
  f0ea f0eb f0f3 f0f8 f0fe f111 f118 f119 f11a f11c f133 f144 f146 f14a f14d f14e f150 f151 f152
  f15b f15c f164 f165 f185 f186 f191 f192 f1ad f1c1 f1c2 f1c3 f1c4 f1c5 f1c6 f1c7 f1c8 f1c9 f1cd
  f1d8 f1e3 f1ea f1f6 f1f9 f20a f247 f248 f249 f24d f252 f254 f255 f256 f257 f258 f259 f25a f25b
  f25d f271 f272 f273 f274 f279 f27a f28b f28d f2b4 f2b5 f2b6 f2b9 f2bb f2bd f2c1 f2c2 f2d0 f2d1
  f2d2 f2dc f2ed f302 f328 f34e f358 f359 f35a f35b f3a5 f3d1 f410 f43a f43f f441 f443 f445 f447
  f45c f4ad f4da f556 f567 f579 f57a f57f f580 f581 f582 f583 f584 f585 f586 f587 f588 f589 f58a
  f58b f58c f596 f597 f598 f599 f59a f59b f59c f5a4 f5a5 f5b3 f5b4 f5b8 f5c0 f5c2 f5c8
`);

/** Codepoints of logos, which only the Brands font has. */
export const LOGOS: ReadonlySet<string> = set(`
  e007 e013 e01a e01e e049 e052 e055 e056 e057 e077 e078 e079 e07a e07b e07c e07d e07e e07f e080
  e081 e082 e083 e084 e087 e088 e2d0 e340 e360 e3d9 e40f e43a e44a e499 e49b e4a0 e530 e531 e570
  e5ac e5ad e5ae e5c6 e5c7 e60b e60c e618 e619 e61a e61b e62b e62d e62e e62f e63b e63c e63d e640
  e641 e65c e663 e671 e67b e67c e683 e684 e693 e694 e69f e6a2 e6a3 e7cf e7d0 e7d4 e7d5 e7d6 e7d7
  e7d8 e7d9 e7da e7db e7dc e7dd e7de e7e2 e7e3 e7e4 e7ff e812 e833 e838 e840 e844 e851 e852 e853
  e854 e855 e856 e857 e858 e859 e85a e85b e85c e85d e85e e85f e860 e861 e863 e864 e865 e866 e867
  e868 e869 e86a e86b e86d e86e e86f e879 e87b e88a e8ab e8ac e8ad e8ae e8b1 e8b2 e8b3 e8b4 e8b5
  e8b6 e8b7 e8b8 e8b9 e8ba e8bb e8bc e8bd e8be e8bf e8c0 e8c1 e8c2 e8c7 f081 f082 f08c f092 f099
  f09a f09b f0d2 f0d3 f0d4 f0d5 f0e1 f113 f136 f13b f13c f15a f167 f168 f169 f16b f16c f16d f16e
  f170 f171 f173 f174 f179 f17a f17b f17c f17d f17e f180 f181 f184 f189 f18a f18b f18c f18d f194
  f198 f19a f19b f19e f1a0 f1a1 f1a2 f1a3 f1a4 f1a5 f1a6 f1a7 f1a8 f1a9 f1aa f1b4 f1b5 f1b6 f1b7
  f1bc f1bd f1be f1ca f1cb f1cc f1d0 f1d1 f1d2 f1d3 f1d4 f1d5 f1d6 f1d7 f1e7 f1e8 f1e9 f1ed f1ee
  f1f0 f1f1 f1f2 f1f3 f1f4 f1f5 f202 f203 f208 f209 f20d f20e f210 f211 f212 f213 f214 f215 f216
  f231 f232 f237 f23a f23b f23c f23d f23e f24b f24c f25e f260 f261 f263 f264 f265 f266 f267 f268
  f269 f26a f26b f26d f26e f270 f27c f27d f27e f280 f281 f282 f284 f285 f286 f287 f288 f289 f28a
  f293 f294 f296 f297 f298 f299 f2a5 f2a6 f2a9 f2aa f2ab f2ad f2ae f2b0 f2b1 f2b2 f2b3 f2b8 f2c4
  f2c5 f2c6 f2d5 f2d6 f2d7 f2d8 f2d9 f2da f2dd f2de f2e0 f35c f368 f369 f36a f36b f36c f36d f36e
  f36f f370 f371 f372 f373 f374 f375 f378 f379 f37a f37b f37c f37d f37f f380 f383 f384 f385 f388
  f38b f38c f38d f38e f38f f391 f392 f393 f394 f395 f396 f397 f399 f39a f39d f39e f39f f3a1 f3a2
  f3a3 f3a4 f3a6 f3a7 f3a8 f3a9 f3aa f3ab f3ac f3ad f3ae f3af f3b0 f3b1 f3b2 f3b4 f3b5 f3b6 f3b7
  f3b8 f3b9 f3ba f3bb f3bc f3bd f3c0 f3c3 f3c4 f3c6 f3c8 f3ca f3cb f3cc f3d0 f3d2 f3d3 f3d4 f3d5
  f3d6 f3d7 f3d8 f3d9 f3da f3db f3dc f3df f3e1 f3e2 f3e3 f3e4 f3e6 f3e7 f3e8 f3e9 f3ea f3eb f3ec
  f3ee f3f3 f3f5 f3f6 f3f7 f3f8 f3f9 f402 f403 f404 f405 f407 f408 f409 f40a f40b f40c f40d f411
  f412 f413 f414 f415 f416 f417 f419 f41a f41b f41c f41d f41e f41f f420 f421 f423 f426 f427 f428
  f429 f42a f42b f42c f42d f42e f42f f430 f431 f44d f452 f457 f459 f4d5 f4e4 f4e5 f4e7 f4e8 f4e9
  f4ea f4eb f4ec f4ed f4ee f4ef f4f0 f4f1 f4f2 f4f3 f4f4 f4f5 f4f6 f4f7 f4f8 f4f9 f50a f50b f50c
  f50d f50e f50f f510 f511 f512 f513 f514 f592 f59e f5a3 f5a8 f5b2 f5b5 f5be f5c6 f5cc f5cf f5f1
  f5f7 f5fa f60f f612 f63f f642 f69d f6c9 f6ca f6cc f6dc f730 f731 f75d f77a f77b f785 f789 f78d
  f790 f791 f797 f798 f799 f7af f7b0 f7b1 f7b3 f7bb f7bc f7c6 f7d3 f7d6 f7df f7e0 f7e1 f7e3 f834
  f835 f836 f837 f838 f839 f83a f83b f83c f83d f83f f840 f841 f842 f89e f8a6 f8ca f8d2 f8e1 f8e8
`);
