import {readFileSync,writeFileSync} from 'node:fs'
const read=path=>readFileSync('dist/'+path,'utf8')
const page=read('index.html')
 .replace(/<script[^>]*src="\/([^"]+)"[^>]*><\/script>/,(_,path)=>'<script type="module">'+read(path)+'</script>')
 .replace(/<link[^>]*href="\/([^"]+)"[^>]*>/,(_,path)=>'<style>'+read(path)+'</style>')
writeFileSync('LogicMap.html',page)
