-- An inout port that the port map of a binding indication gives another
-- name, in a generate statement: a driver on each side of it.
--
-- std: 2008

library ieee;
use ieee.std_logic_1164.all;

entity pad is
  port (
    io : inout std_logic;
    oe, d : in std_logic;
    q : out std_logic
  );
end entity pad;

architecture a of pad is
begin
  io <= d when oe = '1' else 'Z';
  q <= io;
end architecture a;

library ieee;
use ieee.std_logic_1164.all;

entity inout_tb is
end entity inout_tb;

architecture sim of inout_tb is
  component p is
    port (w : inout std_logic; e, i : in std_logic; o : out std_logic);
  end component p;

  signal net : std_logic;
  signal oe : std_logic_vector(0 to 1) := "10";
  signal d : std_logic_vector(0 to 1) := "01";
  signal q : std_logic_vector(0 to 1);
begin
  g : for k in 0 to 1 generate
    for all : p use entity work.pad(a)
      port map (io => w, oe => e, d => i, q => o);
  begin
    u : p port map (w => net, e => oe(k), i => d(k), o => q(k));
  end generate g;

  net <= 'L';

  stim : process is
    type table is array (natural range <>) of std_logic_vector(0 to 1);
    constant steps : table := ("10", "01", "11", "00");
  begin
    for n in steps'range loop
      oe <= steps(n);
      wait for 1 ns;
      report to_string(steps(n)) & " " & to_string(net) & " " &
        to_string(q);
    end loop;
    wait;
  end process stim;
end architecture sim;
