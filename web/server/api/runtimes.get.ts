import { z } from 'zod'
import { publicContent } from '../utils/public-content'
import { cachedRead } from '../utils/cached-read'
import { upstream } from '../utils/upstream'

const runtimeSchema = z.object({ id: z.string(), label: z.string() })
const languageSchema = z.object({ key: z.string(), label: z.string(), runtimes: z.array(runtimeSchema) })
// languages lists every runtime, retired ones too, and is kept in maintenance; an older API does not send it.
const catalog = z.object({ replacements: z.record(z.string(), z.string()).default({}), items: z.array(runtimeSchema), compatibility: z.array(runtimeSchema).optional(), languages: z.array(languageSchema).default([]), maintenance: z.boolean().default(false) })
// Every page reads the catalog, on each render, each move to another page and every 30 seconds, and it changes only
// when the judge is deployed or goes into maintenance. Each server process reads it from the API at most once in 15
// seconds. A read the API refuses under load answers the catalog of the last 5 minutes, because a missing catalog
// makes every open page stop taking submissions.
const cached = cachedRead<z.infer<typeof catalog>>(15_000, 300_000)
export default defineEventHandler(async event => {
  const data = await cached(async () => {
    return upstream(catalog, await publicContent(event, '/runtimes'))
  })
  setResponseHeader(event, 'Cache-Control', 'no-store')
  return data
})
