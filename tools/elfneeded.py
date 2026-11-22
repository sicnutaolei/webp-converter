import sys, struct

def parse(path):
    d=open(path,'rb').read()
    assert d[:4]==b'\x7fELF'
    is64=d[4]==2
    end='<' if d[5]==1 else '>'
    if is64:
        e_shoff=struct.unpack_from(end+'Q',d,0x28)[0]
        e_shentsize=struct.unpack_from(end+'H',d,0x3A)[0]
        e_shnum=struct.unpack_from(end+'H',d,0x3C)[0]
    else:
        e_shoff=struct.unpack_from(end+'I',d,0x20)[0]
        e_shentsize=struct.unpack_from(end+'H',d,0x2E)[0]
        e_shnum=struct.unpack_from(end+'H',d,0x30)[0]
    secs=[]
    for i in range(e_shnum):
        off=e_shoff+i*e_shentsize
        if is64:
            name,typ,flags,addr,offset,size,link,info,align,entsize=struct.unpack_from(end+'IIQQQQIIQQ',d,off)
        else:
            name,typ,flags,addr,offset,size,link,info,align,entsize=struct.unpack_from(end+'IIIIIIIIII',d,off)
        secs.append(dict(name=name,typ=typ,offset=offset,size=size,link=link,entsize=entsize))
    strtab=secs[[s['typ'] for s in secs].index(3)]
    def sname(o):
        e=d.index(b'\0',strtab['offset']+o)
        return d[strtab['offset']+o:e].decode()
    needed=[]; interp=None
    for s in secs:
        if s['typ']==6:  # DYNAMIC
            entsz=16 if is64 else 8
            for p in range(s['offset'],s['offset']+s['size'],entsz):
                if is64: tag,val=struct.unpack_from(end+'qQ',d,p)
                else: tag,val=struct.unpack_from(end+'iI',d,p)
                if tag==0: break
                if tag==1: needed.append(sname(val))
        if s['typ']==3 and interp is None and False: pass
        if s['name'] and sname(s['name'])=='.interp':
            interp=d[s['offset']:s['offset']+s['size']].rstrip(b'\0').decode()
    # GLIBC versions
    vers=set()
    import re
    for m in re.finditer(rb'GLIBC_2\.\d+', d):
        vers.add(m.group().decode())
    return needed, interp, sorted(vers)

for p in sys.argv[1:]:
    n,i,v=parse(p)
    print(p)
    print('  interp:',i)
    print('  needed:',n)
    print('  glibc:',v[-5:] if v else 'none')
