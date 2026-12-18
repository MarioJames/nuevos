# Sandbox image for letting the model work on office files and code.
# It extends the Onlyboxes runtime image; the user, workdir and entrypoint
# of that image stay unchanged, because nothing here sets them.
FROM coolfan1024/onlyboxes-runtime:default

RUN apt-get update \
	&& DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
		libreoffice-writer libreoffice-calc libreoffice-impress \
		pandoc poppler-utils fontconfig fonts-noto-cjk fonts-dejavu-core \
		build-essential sqlite3 zip unzip file \
	&& fc-cache -f \
	&& rm -rf /var/lib/apt/lists/*

RUN pip install --no-cache-dir \
		pandas numpy scipy matplotlib seaborn python-pptx xlsxwriter \
		pdfplumber reportlab lxml pytest PyPDF2 odfpy \
	&& npm install -g pptxgenjs tsx typescript \
	&& npm cache clean --force

# matplotlib from pip reads no /etc/matplotlibrc by itself, and of the Noto CJK
# collection it sees only the first face, which has the Chinese glyphs too.
RUN printf 'font.sans-serif: Noto Sans CJK JP, DejaVu Sans\naxes.unicode_minus: False\n' > /etc/matplotlibrc
ENV MATPLOTLIBRC=/etc/matplotlibrc
