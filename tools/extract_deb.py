import sys, os, io, tarfile, lzma, struct

def ar_members(path):
    with open(path,'rb') as f:
        assert f.read(8)==b'!<arch>\n'
        while True:
            hdr=f.read(60)
            if len(hdr)<60: break
            name=hdr[0:16].decode('utf-8','replace').strip()
            size=int(hdr[48:58].decode().strip())
            data=f.read(size)
            if size%2: f.read(1)
            yield name,data

def extract(deb, outdir):
    os.makedirs(outdir, exist_ok=True)
    for name,data in ar_members(deb):
        if name.startswith('data.tar'):
            if name.endswith('.xz'):
                data=lzma.decompress(data)
            tf=tarfile.open(fileobj=io.BytesIO(data))
            tf.extractall(outdir)
            print('extracted', deb, '->', outdir, len(tf.getnames()), 'files')

for d in sys.argv[1:]:
    base=os.path.basename(d).split('_')[0]
    arch=[p for p in os.path.basename(d).split('_') if p.startswith(('amd64','arm64'))][0]
    extract(d, os.path.join('debroot', arch, base))
