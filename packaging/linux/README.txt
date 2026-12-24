Laz для Linux. Нужны systemd, iproute2, nftables и GTK 3 (в Ubuntu, Debian и Fedora они обычно уже есть).

Окно:             ./laz-gui   (при первом запуске предложит поставить службу)
Без окна:         sudo service/install.sh
Управление:       /usr/lib/laz/laz
Удаление:         sudo service/uninstall.sh   (с --purge — вместе с серверами)

Защита DNS работает только с systemd-resolved.
