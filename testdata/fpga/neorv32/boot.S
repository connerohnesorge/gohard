# The program of the system on the UP5K (#107). It prints a banner on
# UART0 at 1 MBd, tests the data memory, then copies the inputs to the
# LEDs and sends back what it receives, plus one.
#
# image.sh makes neorv32_imem_image.vhd of it.
	.option norvc
	.equ UART, 0xfff50000
	.equ GPIO, 0xfffc0000
	.equ DMEM, 0x80000000
_start:
	li   sp, DMEM + 0x2000
	li   s0, UART
	li   s1, GPIO
	li   t0, (5 << 6) | 1       # 12 MHz / 2 / 6, enabled
	sw   t0, 0(s0)
	la   a0, banner
	jal  puts

	# Every word of the memory gets a value of its own; the sum of what
	# is read back must be that of what was written.
	li   t0, DMEM
	li   t1, DMEM + 0x2000
	li   t2, 0x12345678
	li   a1, 0
1:	sw   t2, 0(t0)
	add  a1, a1, t2
	slli t3, t2, 5
	xor  t2, t2, t3
	srli t3, t2, 7
	add  t2, t2, t3
	addi t0, t0, 128            # one word in 32 is enough
	bltu t0, t1, 1b
	li   t0, DMEM
2:	lw   t3, 0(t0)
	sub  a1, a1, t3
	addi t0, t0, 128
	bltu t0, t1, 2b
	la   a0, good
	beqz a1, 3f
	la   a0, bad
3:	jal  puts

	# The bytes and halves of a word.
	li   t0, DMEM + 0x40
	li   t1, 0x41424344
	sw   t1, 0(t0)
	li   t1, 0x7a
	sb   t1, 1(t0)
	lhu  a0, 0(t0)
	lb   a1, 3(t0)
	add  a0, a0, a1
	jal  hex
	la   a0, end
	jal  puts

loop:	lw   t0, 0(s1)              # inputs
	sw   t0, 4(s1)              # outputs
	lw   t0, 0(s0)
	srli t0, t0, 16             # something received?
	andi t0, t0, 1
	beqz t0, loop
	lw   a0, 4(s0)
	andi a0, a0, 0xff
	addi a0, a0, 1
	jal  putc
	j    loop

puts:	mv   s3, ra
	mv   s2, a0
1:	lbu  a0, 0(s2)
	beqz a0, 2f
	jal  putc
	addi s2, s2, 1
	j    1b
2:	mv   ra, s3
	ret

putc:	lw   t0, 0(s0)
	srli t0, t0, 19             # room to send?
	andi t0, t0, 1
	beqz t0, putc
	sw   a0, 4(s0)
	ret

hex:	mv   s3, ra
	mv   s4, a0
	li   s5, 28
1:	srl  a0, s4, s5
	andi a0, a0, 15
	la   t1, digits
	add  t1, t1, a0
	lbu  a0, 0(t1)
	jal  putc
	addi s5, s5, -4
	bgez s5, 1b
	mv   ra, s3
	ret

banner:	.asciz "\r\n\r\nNEORV32 on a UP5K, built by GoHard\r\nDMEM: "
good:	.asciz "ok\r\nHEX:  "
bad:	.asciz "BAD\r\nHEX:  "
digits:	.ascii "0123456789abcdef"
end:	.asciz "\r\nCMD:> "
