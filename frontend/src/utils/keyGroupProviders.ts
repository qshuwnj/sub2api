import type { GroupPlatform } from '@/types'

export type KeyGroupProvider = 'anthropic' | 'openai' | 'jailbreak' | 'domestic' | 'other'

export const KEY_GROUP_PROVIDERS = ['anthropic', 'openai', 'jailbreak', 'domestic', 'other'] as const

// Ordinary groups follow the upstream platform; named jailbreak groups have their own collection.
const PROVIDER_BY_PLATFORM: Record<GroupPlatform, KeyGroupProvider> = {
  anthropic: 'anthropic',
  openai: 'openai',
  kimi: 'domestic',
  zhipu: 'domestic',
  deepseek: 'domestic',
  minimax: 'domestic',
  gemini: 'other',
  grok: 'other',
  antigravity: 'other',
  composite: 'other',
  opencode_go: 'other',
  typesafe: 'other',
  command_code: 'other',
  cline: 'other'
}

export function getKeyGroupProvider(platform: GroupPlatform, name = ''): KeyGroupProvider {
  // Do not inspect descriptions: ordinary groups may explicitly prohibit jailbreaks there.
  if (/破甲|无审查|去审查|零拒绝/u.test(name)) return 'jailbreak'
  return PROVIDER_BY_PLATFORM[platform] ?? 'other'
}

// Collections use representative provider marks rather than an invented brand logo.
export const KEY_GROUP_PROVIDER_ICONS: Record<KeyGroupProvider, GroupPlatform[]> = {
  anthropic: ['anthropic'],
  openai: ['openai'],
  jailbreak: ['openai', 'deepseek'],
  domestic: ['deepseek', 'kimi'],
  other: ['gemini', 'grok']
}
