import { Client } from "../src/index.ts"

const [source = ".", name = "sdk-quickstart"] = process.argv.slice(2)
const client = new Client()

const workspace = await client.create({
  name,
  source,
  log: (chunk) => process.stderr.write(chunk),
})
try {
  console.log(
    `ready: ${workspace.name} in ${workspace.folder} as ${workspace.user}`,
  )
  await client.exec(name, ["ls", "-la"], {
    stdout: (chunk) => process.stdout.write(chunk),
    stderr: (chunk) => process.stderr.write(chunk),
  })
} finally {
  await client.delete(name)
}
