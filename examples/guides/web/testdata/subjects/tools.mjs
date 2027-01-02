// What the checks of the subject guides share.
import assert from "node:assert/strict"
import {execFileSync} from "node:child_process"
import {mkdirSync, readdirSync, readFileSync, writeFileSync} from "node:fs"
import {dirname, join} from "node:path"

export function tools(app,run,env=process.env) {
  const at=path=>join(app,path)
  const found=name=>readdirSync(at("db/migrate")).filter(file=>file.endsWith("_"+name+".sql"))
  return {
    at,
    sh:script=>run(app,script),
    write(path,text) {
      mkdirSync(dirname(at(path)),{recursive:true})
      writeFileSync(at(path),text)
    },
    read:path=>readFileSync(at(path),"utf8"),
    edit(path,from,to) {
      const parts=readFileSync(at(path),"utf8").split(from)
      assert.equal(parts.length,2,path+": "+from)
      writeFileSync(at(path),parts.join(to))
    },
    migration(name) {
      assert.equal(found(name).length,1,name)
      return "db/migrate/"+found(name)[0]
    },
    sql:text=>execFileSync("sqlite3",[at("db/development.sqlite3"),"PRAGMA foreign_keys=ON; "+text],{encoding:"utf8",stdio:"pipe"}).trim(),
    fails(script,message) {
      let output
      try { output=execFileSync("sh",["-ec","exec 2>&1\n"+script],{cwd:app,env,encoding:"utf8"}) }
      catch(error) { assert.ok(error.stdout.includes(message),"expected "+message+"\n"+error.stdout); return }
      assert.fail("expected a failure from "+script+"\n"+output)
    },
  }
}

// pick finds a guide's example by a part of its text.
export const pick=blocks=>text=>{
  const found=blocks.find(block=>block.includes(text))
  assert.ok(found,text)
  return found
}
export const method=(source,receiver,name)=>{
  const found=source.match(new RegExp("^func \\((?:\\w+ )?\\*?"+receiver+"\\) "+name+"\\([^]*?^}\\n","m"))
  assert.ok(found,receiver+"."+name)
  return found[0]
}
