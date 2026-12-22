-- The NEORV32 system of #107 on the pins of an UP5K: 12 MHz, 8 KiB each
-- of instruction and data memory, four inputs and outputs and UART0.
library ieee;
use ieee.std_logic_1164.all;
library neorv32;

entity soc is
  port (
    clk      : in  std_logic;
    rstn     : in  std_logic;
    gpio_in  : in  std_logic_vector(3 downto 0);
    gpio_out : out std_logic_vector(3 downto 0);
    uart_rx  : in  std_logic;
    uart_tx  : out std_logic
  );
end entity;

architecture rtl of soc is
  signal inputs  : std_ulogic_vector(31 downto 0);
  signal outputs : std_ulogic_vector(31 downto 0);
begin
  inputs   <= x"0000000" & gpio_in;
  gpio_out <= outputs(3 downto 0);

  core : entity neorv32.neorv32_top
    generic map (
      CLOCK_FREQUENCY  => 12_000_000,
      BOOT_MODE_SELECT => 2, -- the instruction memory has the program
      IMEM_EN          => true,
      IMEM_SIZE        => 8 * 1024,
      DMEM_EN          => true,
      DMEM_SIZE        => 8 * 1024,
      IO_GPIO_NUM      => 4,
      IO_UART0_EN      => true
    )
    port map (
      clk_i       => clk,
      rstn_i      => rstn,
      gpio_i      => inputs,
      gpio_o      => outputs,
      uart0_rxd_i => uart_rx,
      uart0_txd_o => uart_tx
    );
end architecture;
