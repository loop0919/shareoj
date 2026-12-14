import { z } from 'zod'

export const visibilitySchema = z.object({ public: z.boolean(), activity: z.boolean(), named: z.boolean() })
const count = z.number().int().nonnegative()
const slot = z.object({ id: z.string(), result: z.string() })
export const statisticsSchema = z.object({
  values: z.record(z.string(), count),
  ranks: z.record(z.string(), count),
  problems: z.array(z.object({
    id: z.string(), title: z.string(), level: count, published: z.boolean(), languages: z.array(z.string()),
  })),
  historyVisible: z.boolean(),
  activity: z.array(z.object({
    date: z.string(), submitted: count, accepted: count, first: count, published: count, problems: z.array(z.string()),
  })).optional(),
  difficulty: z.object({ count, set: z.number(), voted: z.number(), absolute: z.number() }).optional(),
  rounds: z.array(z.object({ at: z.string(), easy: slot, hard: slot })),
  contests: z.array(z.object({
    id: z.string(), title: z.string(), startsAt: z.string(), rank: count, participants: count, score: z.string(), solved: count, problems: count,
  })),
})
export type Statistics = z.infer<typeof statisticsSchema>
export const rankingSchema = z.object({
  total: count, items: z.array(z.object({ handle: z.string(), value: count, rank: count })),
})
