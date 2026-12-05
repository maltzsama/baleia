package arrowipc

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTakeRowsKeepsTheOrderAsked(t *testing.T) {
	t.Parallel()
	file := writeInt64File(t, 2*recordBatchSize+10)

	// Scattered over three batches, descending and out of order, in chunks of
	// two so the chunk boundaries are crossed.
	last := int64(2*recordBatchSize + 9)
	rows := []int64{last, 3, int64(recordBatchSize), 2, int64(recordBatchSize) - 1, 0, last - 1}
	var out bytes.Buffer
	require.NoError(t, TakeRows(&out, bytes.NewReader(file), rows, 2))
	require.Equal(t, rows, int64Column(t, out.Bytes()))
}

func TestTakeRowsOfNothingIsAnEmptyStream(t *testing.T) {
	t.Parallel()
	file := writeInt64File(t, 5)
	var out bytes.Buffer
	require.NoError(t, TakeRows(&out, bytes.NewReader(file), nil, 0))
	require.Empty(t, int64Column(t, out.Bytes()))
}

func TestTakeRowsPastTheEndFails(t *testing.T) {
	t.Parallel()
	file := writeInt64File(t, 5)
	var out bytes.Buffer
	require.Error(t, TakeRows(&out, bytes.NewReader(file), []int64{recordBatchSize * 3}, 0))
}

func TestTakeRowsRefusesAStream(t *testing.T) {
	t.Parallel()
	file := writeInt64File(t, 5)
	stream, err := SliceRows(bytes.NewReader(file), 0, 0)
	require.NoError(t, err)
	var out bytes.Buffer
	require.ErrorIs(t, TakeRows(&out, bytes.NewReader(stream), []int64{1}, 0), ErrNotFile)
}
