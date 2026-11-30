// Register the operator's /ban and /unban as commands of the operator's Discord server, replacing the commands the
// application had there. Run once after creating the application:
//   DISCORD_APPLICATION_ID=… DISCORD_GUILD_ID=… DISCORD_BOT_TOKEN=… bun scripts/discord-commands.mjs
// The token is read from the environment only and is printed nowhere.

const commands = [
  { name: 'ban', description: 'アカウントを停止する', options: [
    { type: 3, name: 'target', description: 'ユーザーIDか、公開物のURL', required: true }] },
  { name: 'unban', description: '停止を取り消す', options: [
    { type: 4, name: 'number', description: '停止の番号', required: true, min_value: 1 }] },
]

// registerCommands returns the exit code. Without every variable it sends nothing.
export async function registerCommands(env, fetch, log = console) {
  const missing = ['DISCORD_APPLICATION_ID', 'DISCORD_GUILD_ID', 'DISCORD_BOT_TOKEN'].filter(name => !env[name])
  if (missing.length) {
    log.error(`Set ${missing.join(', ')}.`)
    return 1
  }
  const token = env.DISCORD_BOT_TOKEN
  // Whatever comes back is printed with the token masked, in case some message repeats it.
  const masked = text => String(text).replaceAll(token, '***')
  const url = `https://discord.com/api/v10/applications/${encodeURIComponent(env.DISCORD_APPLICATION_ID)}/guilds/${encodeURIComponent(env.DISCORD_GUILD_ID)}/commands`
  try {
    const response = await fetch(url, { method: 'PUT', headers: { 'Authorization': `Bot ${token}`, 'Content-Type': 'application/json' }, body: JSON.stringify(commands) })
    if (!response.ok) {
      log.error(masked(`Discord answered ${response.status}: ${await response.text()}`))
      return 1
    }
    const registered = await response.json()
    log.log(`Registered ${registered.map(command => `/${command.name}`).join(', ')}`)
    return 0
  }
  catch (error) {
    log.error(masked(`Cannot register the commands: ${error.message}`))
    return 1
  }
}

if (import.meta.main) process.exitCode = await registerCommands(process.env, fetch)
