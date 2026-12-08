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
  cline: 'other',
  ollama_cloud: 'other'
}

export function getKeyGroupProvider(platform: GroupPlatform, name = ''): KeyGroupProvider {
  // Do not inspect descriptions: ordinary groups may explicitly prohibit jailbreaks there.
  if (/破甲|无审查|去审查|零拒绝/u.test(name)) return 'jailbreak'
  return PROVIDER_BY_PLATFORM[platform] ?? 'other'
}

export function getKeyGroupHighlight(name: string): 'rose' | 'gold' | 'violet' | false {
  // Highlight only the featured groups, independently of the broader provider category.
  switch (name.normalize('NFKC').replace(/\s+/gu, '').toLowerCase()) {
    case '新deep破甲(猫)':
    case 'deepseek自部署破甲无审查版':
    case 'deepseek自部署(无审查版本)满血':
    case 'deepseek自部署无审查-秘书':
      return 'rose'
    case 'gpt破甲满血过云审(推荐)':
      return 'gold'
    case 'gpt破甲超级黑化':
    case 'gpt破甲满血超强版':
      return 'violet'
    default:
      return false
  }
}

// Collections use representative provider marks rather than an invented brand logo.
export const KEY_GROUP_PROVIDER_ICONS: Record<KeyGroupProvider, GroupPlatform[]> = {
  anthropic: ['anthropic'],
  openai: ['openai'],
  jailbreak: ['openai', 'deepseek'],
  domestic: ['deepseek', 'kimi'],
  other: ['gemini', 'grok']
}
