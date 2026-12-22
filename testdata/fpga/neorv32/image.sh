#!/bin/sh
# Makes neorv32_imem_image.vhd of boot.S with clang and ld.lld.
# A developer runs it after a change of the program.
set -eu
cd "$(dirname "$0")"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
clang --target=riscv32 -march=rv32i -mno-relax -nostdlib \
	-ffreestanding -c boot.S -o "$tmp/boot.o"
ld.lld -Ttext=0 --oformat=binary -o "$tmp/boot.bin" "$tmp/boot.o"
size=$(wc -c <"$tmp/boot.bin")
{
	cat <<EOF
-- The program of boot.S, made by image.sh; do not edit. It stands for
-- the application image of NEORV32.
library ieee;
use ieee.std_logic_1164.all;

package neorv32_imem_image is

  type rom_t is array (0 to 255) of std_ulogic_vector(31 downto 0);
  constant image_size_c : natural := $size;
  constant image_data_c : rom_t := (
EOF
	od -An -v -tx4 -w4 "$tmp/boot.bin" | sed 's/ *\(.*\)/    x"\1",/'
	echo '    others => x"00000000");'
	echo
	echo 'end package;'
} >neorv32_imem_image.vhd
