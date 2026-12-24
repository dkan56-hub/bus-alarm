#!/usr/bin/env bash
# 서버 첫 설치(Ubuntu 24.04, Lightsail 서울 2GB). 오너가 서버에 root로 한 번 실행한다. 다시 실행해도 된다.
#   sudo bash server-setup.sh "<배포용 SSH 공개 키 한 줄>"
# 하는 일: Docker 설치, 방화벽(22·80·443만), 스왑 2GB, 배포용 사용자 deploy(docker 그룹, SSH 키),
#          디렉터리 /srv/bus-alarm/{production,staging}, 매일 DB 백업 cron.
# Lightsail 콘솔 방화벽(네트워킹 탭)도 22·80·443(+443/udp)만 열어 둔다. Docker가 연 포트는 ufw를 거치지 않으므로
# compose는 Caddy의 80·443 외에는 127.0.0.1에만 연다.
set -euo pipefail
pubkey=${1:?usage: server-setup.sh "<ssh public key>"}

timedatectl set-timezone Asia/Seoul
apt-get update -q
apt-get install -yq ca-certificates curl ufw
command -v docker >/dev/null || curl -fsSL https://get.docker.com | sh
systemctl enable --now docker

ufw default deny incoming
ufw default allow outgoing
ufw allow 22/tcp
ufw allow 80/tcp
ufw allow 443/tcp
ufw allow 443/udp
ufw --force enable

if [ ! -f /swapfile ]; then
    fallocate -l 2G /swapfile && chmod 600 /swapfile && mkswap /swapfile && swapon /swapfile
    echo '/swapfile none swap sw 0 0' >>/etc/fstab
fi

id deploy >/dev/null 2>&1 || useradd -m -s /bin/bash deploy
usermod -aG docker deploy
install -d -m 700 -o deploy -g deploy /home/deploy/.ssh
grep -qxF "$pubkey" /home/deploy/.ssh/authorized_keys 2>/dev/null || echo "$pubkey" >>/home/deploy/.ssh/authorized_keys
chown deploy:deploy /home/deploy/.ssh/authorized_keys
chmod 600 /home/deploy/.ssh/authorized_keys

install -d -m 750 -o deploy -g deploy /srv/bus-alarm /srv/bus-alarm/production /srv/bus-alarm/staging
touch /var/log/bus-alarm-backup.log && chown deploy:deploy /var/log/bus-alarm-backup.log
cat >/etc/cron.d/bus-alarm-backup <<'CRON'
30 4 * * * deploy /srv/bus-alarm/production/deploy/backup.sh /srv/bus-alarm/backup.env >>/var/log/bus-alarm-backup.log 2>&1
CRON

cat <<'DONE'
서버 준비 끝. 다음(docs/deploy.md):
  1) /srv/bus-alarm/edge.env, backup.env, production/app.env, staging/app.env 를 예시대로 채우고 chmod 600
  2) GitHub Actions secrets(SSH_HOST 등) 등록 후 main에 병합하면 스테이징부터 배포된다
DONE
