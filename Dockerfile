# Local wrapper around upstream fytroy/DockerChat (source in ./src)
FROM python:3.9-slim
WORKDIR /app
COPY src/requirements.txt .
RUN pip install --no-cache-dir -r requirements.txt
COPY src/ .
# Hardening: secret key from env, no Flask debug mode
RUN sed -i "s|app.config\[.SECRET_KEY.\] = .secret!.|app.config[\"SECRET_KEY\"] = os.environ.get(\"SECRET_KEY\", \"change-me\")|; s|debug=True|debug=False|" app.py \
 && grep -q "os.environ.get(\"SECRET_KEY\"" app.py && grep -q "debug=False" app.py
# Local admin page (/admin) and client hook for room changes
COPY admin.py run.py patch_client.py ./
RUN python patch_client.py && rm patch_client.py
CMD ["python", "run.py"]
